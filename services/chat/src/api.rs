//! The gRPC calls. Every one starts with `caller` (PostBotMessage with `authenticate`), and a
//! channel the caller cannot see gives the same NotFound as one that does not exist.

use std::collections::{HashMap, HashSet};
use std::sync::Arc;

use pbjson_types::Timestamp;
use sqlx::{PgConnection, PgPool};
use tonic::{Request, Response, Status};
use uuid::Uuid;

use crate::auth::{Caller, Keys};
use crate::contracts::chat::chat_service_server::ChatService;
use crate::contracts::chat::get_channel_request::By;
use crate::contracts::chat::server_frame::Frame;
use crate::contracts::chat::*;
use crate::hub::Hub;
use crate::identity::Identity;
use crate::queries::{self, ChannelRow, Filter, MessageRow};
use crate::tracker::Tracker;

mod bot;
mod links;
pub mod push;
pub mod socket;

pub struct Api {
    pub pool: PgPool,
    pub keys: Arc<Keys>,
    pub identity: Identity,
    pub tracker: Tracker,
    pub hub: Arc<Hub>,
}

/// The verified caller, with what is needed to call Identity on their behalf.
struct Session {
    who: Caller,
    token: String,
    correlation_id: String,
}

impl Api {
    /// A normal login of someone not known to be deactivated.
    async fn caller<T>(&self, request: &Request<T>) -> Result<Session, Status> {
        let session = self.authenticate(request).await?;
        session.who.require_login()?;

        let mut db = self.db().await?;
        let cached = queries::members(&mut db, &[session.who.member_id])
            .await
            .map_err(internal)?;
        if cached
            .get(&session.who.member_id)
            .is_some_and(|m| !m.active)
        {
            return Err(Status::permission_denied("this account is deactivated"));
        }
        Ok(session)
    }

    /// Any valid token, scoped or not.
    async fn authenticate<T>(&self, request: &Request<T>) -> Result<Session, Status> {
        let header = |name| request.metadata().get(name).and_then(|v| v.to_str().ok());
        // A caller-supplied id ends up in logs, so only a safe shape is accepted.
        let correlation_id = header("x-correlation-id")
            .filter(|v| {
                (1..=100).contains(&v.len())
                    && v.bytes()
                        .all(|b| b.is_ascii_alphanumeric() || b"._-".contains(&b))
            })
            .map(str::to_string)
            .unwrap_or_else(|| Uuid::new_v4().to_string());
        let token = header("authorization")
            .and_then(|v| v.split_once(' '))
            .filter(|(scheme, _)| scheme.eq_ignore_ascii_case("bearer"))
            .map(|(_, token)| token.trim().to_string())
            .ok_or_else(|| Status::unauthenticated("missing bearer token"))?;
        let who = self.keys.verify(&token).await?;
        Ok(Session {
            who,
            token,
            correlation_id,
        })
    }

    async fn db(&self) -> Result<sqlx::pool::PoolConnection<sqlx::Postgres>, Status> {
        self.pool.acquire().await.map_err(internal)
    }

    async fn channels(
        &self,
        db: &mut PgConnection,
        session: &Session,
        filter: Filter,
    ) -> Result<Vec<Channel>, Status> {
        let rows = queries::channels(db, session.who.member_id, filter)
            .await
            .map_err(internal)?;
        let peers: Vec<Uuid> = rows.iter().filter_map(|r| r.dm_peer).collect();
        let people = self
            .identity
            .resolve(db, &peers, &session.token, &session.correlation_id)
            .await
            .map_err(internal)?;
        Ok(rows
            .into_iter()
            .map(|row| {
                let peer = row.dm_peer.map(|id| person(&people, id));
                to_channel(row, peer)
            })
            .collect())
    }

    async fn one_channel(
        &self,
        db: &mut PgConnection,
        session: &Session,
        filter: Filter,
    ) -> Result<Channel, Status> {
        self.channels(db, session, filter)
            .await?
            .pop()
            .ok_or_else(no_channel)
    }

    async fn messages(
        &self,
        db: &mut PgConnection,
        session: &Session,
        rows: Vec<MessageRow>,
    ) -> Result<Vec<Message>, Status> {
        // A deleted message shows neither its mentions nor its links.
        let live: Vec<Uuid> = rows.iter().filter(|r| !r.deleted).map(|r| r.id).collect();
        let mentions = queries::mentions(db, &live).await.map_err(internal)?;
        let mut links = self.task_links(db, session, &rows).await?;

        let ids: HashSet<Uuid> = rows
            .iter()
            .filter_map(|r| r.author_id)
            .chain(mentions.iter().map(|m| m.1))
            .collect();
        let ids: Vec<Uuid> = ids.into_iter().collect();
        let people = self
            .identity
            .resolve(db, &ids, &session.token, &session.correlation_id)
            .await
            .map_err(internal)?;

        Ok(rows
            .into_iter()
            .map(|row| Message {
                id: row.id.to_string(),
                channel_id: row.channel_id.to_string(),
                seq: row.seq,
                kind: match row.kind.as_str() {
                    "system" => MessageKind::System,
                    _ => MessageKind::User,
                } as i32,
                author: row.author_id.map(|id| person(&people, id)),
                body_md: row.body_md,
                mentions: mentions
                    .iter()
                    .filter(|m| m.0 == row.id)
                    .map(|m| person(&people, m.1))
                    .collect(),
                task_links: links.remove(&row.id).unwrap_or_default(),
                created_at: Some(timestamp(row.created_us)),
                edited_at: row.edited_us.map(timestamp),
                deleted: row.deleted,
            })
            .collect())
    }
}

#[tonic::async_trait]
impl ChatService for Api {
    async fn list_channels(
        &self,
        request: Request<ListChannelsRequest>,
    ) -> Result<Response<ListChannelsResponse>, Status> {
        let session = self.caller(&request).await?;
        let req = request.into_inner();
        let filter = Filter {
            kind: match req.kind() {
                ChannelKind::Project => Some("project"),
                ChannelKind::Task => Some("task"),
                ChannelKind::Dm => Some("dm"),
                ChannelKind::Unspecified => None,
            },
            project_id: match req.project_id.as_str() {
                "" => None,
                id => Some(parse(id)?),
            },
            ..Default::default()
        };
        let mut db = self.db().await?;
        let channels = self.channels(&mut db, &session, filter).await?;
        Ok(Response::new(ListChannelsResponse { channels }))
    }

    async fn get_channel(
        &self,
        request: Request<GetChannelRequest>,
    ) -> Result<Response<Channel>, Status> {
        let session = self.caller(&request).await?;
        let filter = match request.into_inner().by {
            Some(By::ChannelId(id)) => Filter {
                id: Some(parse(&id)?),
                ..Default::default()
            },
            Some(By::TaskId(id)) => Filter {
                task_id: Some(parse(&id)?),
                ..Default::default()
            },
            Some(By::ProjectId(id)) => Filter {
                kind: Some("project"),
                project_id: Some(parse(&id)?),
                ..Default::default()
            },
            None => {
                return Err(Status::invalid_argument(
                    "give a channel_id, task_id or project_id",
                ));
            }
        };
        let mut db = self.db().await?;
        Ok(Response::new(
            self.one_channel(&mut db, &session, filter).await?,
        ))
    }

    async fn open_direct_message(
        &self,
        request: Request<OpenDirectMessageRequest>,
    ) -> Result<Response<Channel>, Status> {
        let session = self.caller(&request).await?;
        let me = session.who.member_id;
        let peer = parse(&request.into_inner().member_id)?;
        if peer == me {
            return Err(Status::invalid_argument("you cannot message yourself"));
        }
        let mut db = self.db().await?;
        // Looking both up also puts the caller in the cache, so the peer sees their name.
        let people = self
            .identity
            .resolve(
                &mut db,
                &[me, peer],
                &session.token,
                &session.correlation_id,
            )
            .await
            .map_err(internal)?;
        let other = people
            .get(&peer)
            .ok_or_else(|| Status::not_found("no such member"))?;
        if !other.active || other.kind() == crate::contracts::identity::MemberKind::Bot {
            return Err(Status::failed_precondition(
                "direct messages are only for active people",
            ));
        }

        let mut tx = self.pool.begin().await.map_err(internal)?;
        let id = queries::open_dm(&mut tx, me, peer)
            .await
            .map_err(internal)?;
        tx.commit().await.map_err(internal)?;

        let filter = || Filter {
            id: Some(id),
            ..Default::default()
        };
        let channel = self.one_channel(&mut db, &session, filter()).await?;

        // Show the other person the DM and, both ways, who is online.
        let mut theirs = queries::channels(&mut db, peer, filter())
            .await
            .map_err(internal)?;
        if let Some(row) = theirs.pop() {
            let update = to_channel(row, Some(person(&people, me)));
            self.hub.send(peer, Frame::ChannelUpdated(update));
        }
        self.hub.announce_online(me, &[peer]);
        self.hub.announce_online(peer, &[me]);
        Ok(Response::new(channel))
    }

    async fn join_channel(
        &self,
        request: Request<JoinChannelRequest>,
    ) -> Result<Response<Channel>, Status> {
        let session = self.caller(&request).await?;
        if !session.who.is_admin() {
            return Err(Status::permission_denied("only admins can join a channel"));
        }
        let id = parse(&request.into_inner().channel_id)?;
        let mut db = self.db().await?;
        queries::join(&mut db, session.who.member_id, id)
            .await
            .map_err(internal)?;
        let filter = Filter {
            id: Some(id),
            ..Default::default()
        };
        Ok(Response::new(
            self.one_channel(&mut db, &session, filter).await?,
        ))
    }

    async fn list_messages(
        &self,
        request: Request<ListMessagesRequest>,
    ) -> Result<Response<ListMessagesResponse>, Status> {
        let session = self.caller(&request).await?;
        let req = request.into_inner();
        let id = parse(&req.channel_id)?;
        if req.before_seq < 0 || req.limit < 0 {
            return Err(Status::invalid_argument(
                "before_seq and limit cannot be negative",
            ));
        }
        let limit = match req.limit {
            0 => 50,
            n => i64::from(n.min(100)),
        };
        let mut db = self.db().await?;
        let filter = Filter {
            id: Some(id),
            ..Default::default()
        };
        self.one_channel(&mut db, &session, filter).await?;
        let (rows, has_more) = queries::messages(&mut db, id, req.before_seq, limit)
            .await
            .map_err(internal)?;
        let messages = self.messages(&mut db, &session, rows).await?;
        Ok(Response::new(ListMessagesResponse { messages, has_more }))
    }

    async fn mark_read(
        &self,
        request: Request<MarkReadRequest>,
    ) -> Result<Response<Channel>, Status> {
        let session = self.caller(&request).await?;
        let req = request.into_inner();
        let id = parse(&req.channel_id)?;
        if req.seq < 0 {
            return Err(Status::invalid_argument("seq cannot be negative"));
        }
        let mut db = self.db().await?;
        if !queries::mark_read(&mut db, session.who.member_id, id, req.seq)
            .await
            .map_err(internal)?
        {
            return Err(no_channel());
        }
        let filter = Filter {
            id: Some(id),
            ..Default::default()
        };
        Ok(Response::new(
            self.one_channel(&mut db, &session, filter).await?,
        ))
    }

    async fn get_unread_counts(
        &self,
        request: Request<()>,
    ) -> Result<Response<UnreadCounts>, Status> {
        let session = self.caller(&request).await?;
        let mut db = self.db().await?;
        let rows = queries::channels(&mut db, session.who.member_id, Filter::default())
            .await
            .map_err(internal)?;
        let by_channel: HashMap<String, i64> = rows
            .iter()
            .filter(|r| r.unread > 0)
            .map(|r| (r.id.to_string(), r.unread))
            .collect();
        Ok(Response::new(UnreadCounts {
            total: by_channel.values().sum(),
            by_channel,
        }))
    }

    async fn get_presence(
        &self,
        request: Request<GetPresenceRequest>,
    ) -> Result<Response<GetPresenceResponse>, Status> {
        self.caller(&request).await?;
        let ids = request.into_inner().member_ids;
        if ids.len() > 200 {
            return Err(Status::invalid_argument("at most 200 members at a time"));
        }
        let presence = ids
            .iter()
            .map(|id| Ok(self.hub.presence(parse(id)?)))
            .collect::<Result<_, Status>>()?;
        Ok(Response::new(GetPresenceResponse { presence }))
    }

    async fn post_bot_message(
        &self,
        request: Request<PostBotMessageRequest>,
    ) -> Result<Response<Message>, Status> {
        self.bot_post(request).await
    }
}

fn to_channel(row: ChannelRow, peer: Option<crate::contracts::identity::MemberSummary>) -> Channel {
    Channel {
        id: row.id.to_string(),
        kind: match row.kind.as_str() {
            "project" => ChannelKind::Project,
            "task" => ChannelKind::Task,
            _ => ChannelKind::Dm,
        } as i32,
        project_id: row.project_id.map(|id| id.to_string()).unwrap_or_default(),
        task_id: row.task_id.map(|id| id.to_string()).unwrap_or_default(),
        task_key: row.task_key.unwrap_or_default(),
        name: match &peer {
            Some(p) if !p.display_name.is_empty() => p.display_name.clone(),
            _ => row.name,
        },
        dm_peer: peer,
        last_seq: row.last_seq,
        unread_count: row.unread,
        last_message_at: row.last_message_us.map(timestamp),
        archived: row.archived,
    }
}

/// A person nobody can name right now is still returned, with just the id.
fn person(
    people: &HashMap<Uuid, crate::contracts::identity::MemberSummary>,
    id: Uuid,
) -> crate::contracts::identity::MemberSummary {
    people
        .get(&id)
        .cloned()
        .unwrap_or_else(|| crate::contracts::identity::MemberSummary {
            id: id.to_string(),
            ..Default::default()
        })
}

fn timestamp(micros: i64) -> Timestamp {
    Timestamp {
        seconds: micros.div_euclid(1_000_000),
        nanos: (micros.rem_euclid(1_000_000) * 1000) as i32,
    }
}

fn parse(id: &str) -> Result<Uuid, Status> {
    Uuid::parse_str(id).map_err(|_| Status::invalid_argument("not a valid id"))
}

fn no_channel() -> Status {
    Status::not_found("no such channel")
}

/// The real cause goes to the log; the caller gets generic text.
fn internal(e: sqlx::Error) -> Status {
    tracing::error!(error = %e, "database error");
    Status::internal("something went wrong")
}
