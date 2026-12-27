//! The WebSocket at /ws. Frames are the ClientFrame and ServerFrame messages of chat.proto,
//! sent as JSON text. The first frame must be `authenticate`, because a browser cannot set
//! headers on a WebSocket.

use std::sync::Arc;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use axum::Router;
use axum::extract::State;
use axum::extract::ws::{Message as Wire, WebSocket, WebSocketUpgrade};
use axum::response::Response;
use axum::routing::get;
use serde::Deserialize;
use tokio::time::{Instant, sleep_until, timeout};
use tonic::{Request, Status};
use uuid::Uuid;

use super::{Api, Session, internal, parse};
use crate::contracts::chat::client_frame::Frame as In;
use crate::contracts::chat::server_frame::Frame as Out;
use crate::contracts::chat::*;
use crate::contracts::identity::MemberSummary;
use crate::hub::Hub;
use crate::queries::writes::{self, Refused};
use crate::queries::{self, Filter};

const AUTH_WAIT: Duration = Duration::from_secs(10);
/// The browser pings more often than this; silence means the connection is gone.
const IDLE: Duration = Duration::from_secs(60);
const MAX_FRAME: usize = 64 * 1024;
const MAX_BODY: usize = 4000;
/// Someone is shown offline this long after their last connection closes.
const OFFLINE_AFTER: Duration = Duration::from_secs(3);
/// Typing ends this long after the last frame that said so.
const TYPING_FOR: Duration = Duration::from_secs(5);

#[derive(Clone)]
struct Sockets {
    api: Arc<Api>,
    hub: Arc<Hub>,
}

pub fn router(api: Arc<Api>, hub: Arc<Hub>) -> Router {
    Router::new()
        .route("/ws", get(upgrade))
        .with_state(Sockets { api, hub })
}

async fn upgrade(State(sockets): State<Sockets>, ws: WebSocketUpgrade) -> Response {
    ws.max_message_size(MAX_FRAME)
        .on_upgrade(move |socket| async move { sockets.serve(socket).await })
}

/// A signed-in connection, until its token expires.
struct Login {
    session: Session,
    expires: Instant,
}

impl Sockets {
    /// Checks a token exactly as the gRPC calls do.
    async fn login(&self, access_token: &str) -> Result<Login, Status> {
        let mut request = Request::new(());
        let header = format!("Bearer {access_token}")
            .parse()
            .map_err(|_| Status::unauthenticated("invalid or expired token"))?;
        request.metadata_mut().insert("authorization", header);
        let session = self.api.caller(&request).await?;
        Ok(Login {
            expires: expiry(access_token)?,
            session,
        })
    }

    async fn serve(&self, mut socket: WebSocket) {
        let first = timeout(AUTH_WAIT, next_frame(&mut socket)).await;
        let Ok(Some(Ok(In::Authenticate(auth)))) = first else {
            let e = Status::unauthenticated("the first frame must be authenticate");
            let _ = write(&mut socket, failure(e, "")).await;
            return;
        };
        let mut login = match self.login(&auth.access_token).await {
            Ok(login) => login,
            Err(e) => {
                let _ = write(&mut socket, failure(e, "")).await;
                return;
            }
        };
        let member = login.session.who.member_id;
        let (connection, mut queue, came_online) = self.hub.add(member);
        if let Err(e) = self.ready(&mut socket, &login.session).await {
            tracing::warn!(error = %e, "could not greet a connection");
        }
        // After `ready`, so that people seen for the first time are already in the cache.
        if let Err(e) = self.share_presence(member, came_online).await {
            tracing::warn!(error = %e, "could not share presence");
        }

        let mut heard = Instant::now();
        loop {
            let deadline = login.expires.min(heard + IDLE);
            tokio::select! {
                queued = queue.recv() => {
                    // None means the hub gave up on this connection.
                    let Some(frame) = queued else { break };
                    if write(&mut socket, frame).await.is_err() { break }
                }
                received = next_frame(&mut socket) => {
                    let Some(received) = received else { break };
                    heard = Instant::now();
                    let reply = match received {
                        Ok(In::Authenticate(auth)) => match self.login(&auth.access_token).await {
                            Ok(fresh) if fresh.session.who.member_id == member => {
                                login = fresh;
                                continue;
                            }
                            Ok(_) => Err((Status::permission_denied("that token is someone else's"), String::new())),
                            Err(e) => Err((e, String::new())),
                        },
                        Ok(frame) => self.handle(&login.session, frame).await,
                        Err(e) => Err((e, String::new())),
                    };
                    let reply = match reply {
                        Ok(Some(frame)) => ServerFrame { frame: Some(frame) },
                        Ok(None) => continue,
                        Err((e, client_msg_id)) => failure(e, &client_msg_id),
                    };
                    if write(&mut socket, reply).await.is_err() { break }
                }
                () = sleep_until(deadline) => break,
            }
        }
        if self.hub.remove(member, connection) {
            self.clone().leave(member);
        }
    }

    /// Shows this member who is online, and, if they have just arrived, shows them to others.
    async fn share_presence(&self, member: Uuid, came_online: bool) -> Result<(), Status> {
        let peers = self.peers(member).await?;
        for peer in &peers {
            self.hub.announce_online(*peer, &[member]);
        }
        if came_online {
            self.hub.announce_online(member, &peers);
        }
        Ok(())
    }

    async fn peers(&self, member: Uuid) -> Result<Vec<Uuid>, Status> {
        let mut db = self.api.db().await?;
        queries::presence::peers(&mut db, member)
            .await
            .map_err(internal)
    }

    /// Ends the typing of a member with no connections left, then, after a pause, their
    /// online state.
    fn leave(self, member: Uuid) {
        tokio::spawn(async move {
            for channel in self.hub.typing_in(member) {
                self.end_typing(member, channel, None).await;
            }
            tokio::time::sleep(OFFLINE_AFTER).await;
            match self.peers(member).await {
                Ok(peers) => self.hub.announce_offline(member, &peers),
                Err(e) => tracing::warn!(error = %e, "could not announce someone leaving"),
            }
        });
    }

    async fn set_typing(&self, session: &Session, req: SetTyping) -> Result<(), Status> {
        let me = session.who.member_id;
        let channel = parse(&req.channel_id)?;
        let mut db = self.api.db().await?;
        let filter = Filter {
            id: Some(channel),
            ..Default::default()
        };
        let rows = queries::channels(&mut db, me, filter)
            .await
            .map_err(internal)?;
        let Some(row) = rows.first() else {
            return Err(super::no_channel());
        };
        if row.archived {
            return Err(refused(Refused::Archived));
        }
        drop(db);

        if !req.typing {
            self.end_typing(me, channel, None).await;
            return Ok(());
        }
        let number = self.hub.start_typing(me, channel);
        self.show_typing(session, channel, true).await?;
        let sockets = self.clone();
        tokio::spawn(async move {
            tokio::time::sleep(TYPING_FOR).await;
            sockets.end_typing(me, channel, Some(number)).await;
        });
        Ok(())
    }

    /// Tells the others that someone stopped, if they were shown as typing.
    async fn end_typing(&self, member: Uuid, channel: Uuid, number: Option<u64>) {
        if !self.hub.stop_typing(member, channel, number) {
            return;
        }
        let gone = self.cached(member).await;
        if let Err(e) = self.push_typing(member, channel, gone, false).await {
            tracing::warn!(error = %e, "could not end typing");
        }
    }

    /// The name from the cache, or just the id if there is none.
    async fn cached(&self, member: Uuid) -> MemberSummary {
        let found = match self.api.db().await {
            Ok(mut db) => queries::members(&mut db, &[member]).await.ok(),
            Err(_) => None,
        };
        super::person(&found.unwrap_or_default(), member)
    }

    async fn show_typing(
        &self,
        session: &Session,
        channel: Uuid,
        typing: bool,
    ) -> Result<(), Status> {
        let me = session.who.member_id;
        let mut db = self.api.db().await?;
        let people = self
            .api
            .identity
            .resolve(&mut db, &[me], &session.token, &session.correlation_id)
            .await
            .map_err(internal)?;
        drop(db);
        let who = super::person(&people, me);
        self.push_typing(me, channel, who, typing).await
    }

    async fn push_typing(
        &self,
        typist: Uuid,
        channel: Uuid,
        who: MemberSummary,
        typing: bool,
    ) -> Result<(), Status> {
        let mut db = self.api.db().await?;
        let audience = writes::audience(&mut db, channel).await.map_err(internal)?;
        for (member, _, _) in audience {
            if member != typist {
                let changed = TypingChanged {
                    channel_id: channel.to_string(),
                    member: Some(who.clone()),
                    typing,
                };
                self.hub.send(member, Out::Typing(changed));
            }
        }
        Ok(())
    }

    async fn ready(&self, socket: &mut WebSocket, session: &Session) -> Result<(), Status> {
        let member = session.who.member_id;
        let mut db = self.api.db().await?;
        let people = self
            .api
            .identity
            .resolve(&mut db, &[member], &session.token, &session.correlation_id)
            .await
            .map_err(internal)?;
        let rows = queries::channels(&mut db, member, Filter::default())
            .await
            .map_err(internal)?;
        let ready = Out::Ready(Ready {
            member: Some(super::person(&people, member)),
            total_unread: rows.iter().map(|r| r.unread).sum(),
        });
        write(socket, ServerFrame { frame: Some(ready) })
            .await
            .map_err(|_| Status::unavailable("connection closed"))
    }

    /// Does what one frame asks. The result is the reply to this connection, if any; an
    /// error carries the client_msg_id it belongs to.
    async fn handle(&self, session: &Session, frame: In) -> Result<Option<Out>, (Status, String)> {
        let me = session.who.member_id;
        match frame {
            In::SendMessage(req) => {
                let client_msg_id = req.client_msg_id.clone();
                let ack = self.send(session, req).await;
                ack.map(|a| Some(Out::Ack(a)))
                    .map_err(|e| (e, client_msg_id))
            }
            In::EditMessage(req) => self.edit(session, req).await.map(|()| None).map_err(plain),
            In::DeleteMessage(req) => self
                .delete(session, req)
                .await
                .map(|()| None)
                .map_err(plain),
            In::MarkRead(req) => self.mark_read(me, req).await.map(|()| None).map_err(plain),
            In::Ping(_) => Ok(Some(Out::Pong(Pong {}))),
            In::SetTyping(req) => self
                .set_typing(session, req)
                .await
                .map(|()| None)
                .map_err(plain),
            In::Authenticate(_) => Ok(None),
        }
    }

    async fn send(&self, session: &Session, req: SendMessage) -> Result<Ack, Status> {
        if req.client_msg_id.is_empty() || req.client_msg_id.len() > 100 {
            return Err(Status::invalid_argument(
                "client_msg_id must be 1 to 100 characters",
            ));
        }
        check_body(&req.body_md)?;
        let channel = parse(&req.channel_id)?;
        let mentions = ids(&req.mentioned_member_ids)?;

        let mut tx = self.api.pool.begin().await.map_err(internal)?;
        let sent = writes::send(
            &mut tx,
            session.who.member_id,
            channel,
            &req.client_msg_id,
            &req.body_md,
            &mentions,
        )
        .await
        .map_err(refused)?;
        tx.commit().await.map_err(internal)?;

        self.end_typing(session.who.member_id, channel, None).await;

        // The message is saved now, so a failure to announce it must not fail the send.
        if sent.is_new
            && let Err(e) = self.publish(session, channel, sent.message_id, true).await
        {
            tracing::warn!(correlation_id = %session.correlation_id, error = %e, "could not push a message");
        }
        Ok(Ack {
            client_msg_id: req.client_msg_id,
            message_id: sent.message_id.to_string(),
            seq: sent.seq,
        })
    }

    async fn edit(&self, session: &Session, req: EditMessage) -> Result<(), Status> {
        check_body(&req.body_md)?;
        let message = parse(&req.message_id)?;
        let mentions = ids(&req.mentioned_member_ids)?;
        let mut tx = self.api.pool.begin().await.map_err(internal)?;
        let channel = writes::edit(
            &mut tx,
            session.who.member_id,
            message,
            &req.body_md,
            &mentions,
        )
        .await
        .map_err(refused)?;
        tx.commit().await.map_err(internal)?;
        self.publish(session, channel, message, false).await
    }

    async fn delete(&self, session: &Session, req: DeleteMessage) -> Result<(), Status> {
        let message = parse(&req.message_id)?;
        let mut tx = self.api.pool.begin().await.map_err(internal)?;
        let channel = writes::delete(
            &mut tx,
            session.who.member_id,
            session.who.is_admin(),
            message,
        )
        .await
        .map_err(refused)?;
        tx.commit().await.map_err(internal)?;
        let Some(channel) = channel else {
            return Ok(());
        };
        let mut db = self.api.db().await?;
        for (member, _, _) in writes::audience(&mut db, channel).await.map_err(internal)? {
            let gone = MessageDeleted {
                channel_id: channel.to_string(),
                message_id: message.to_string(),
            };
            self.hub.send(member, Out::MessageDeleted(gone));
        }
        Ok(())
    }

    /// Also tells the member's other tabs, so their badges agree.
    async fn mark_read(&self, member: Uuid, req: MarkReadRequest) -> Result<(), Status> {
        let channel = parse(&req.channel_id)?;
        if req.seq < 0 {
            return Err(Status::invalid_argument("seq cannot be negative"));
        }
        let mut db = self.api.db().await?;
        if !queries::mark_read(&mut db, member, channel, req.seq)
            .await
            .map_err(internal)?
        {
            return Err(super::no_channel());
        }
        let audience = writes::audience(&mut db, channel).await.map_err(internal)?;
        for (who, unread_count, total_unread) in audience {
            if who == member {
                let changed = UnreadChanged {
                    channel_id: channel.to_string(),
                    unread_count,
                    total_unread,
                };
                self.hub.send(who, Out::Unread(changed));
            }
        }
        Ok(())
    }

    /// Pushes a new or edited message to everyone who can see its channel.
    async fn publish(
        &self,
        session: &Session,
        channel: Uuid,
        message: Uuid,
        is_new: bool,
    ) -> Result<(), Status> {
        let mut db = self.api.db().await?;
        let row = writes::message(&mut db, message).await.map_err(internal)?;
        let Some(built) = self.api.messages(&mut db, session, vec![row]).await?.pop() else {
            return Ok(());
        };
        let author = session.who.member_id;
        let audience = writes::audience(&mut db, channel).await.map_err(internal)?;
        for (member, unread_count, total_unread) in audience {
            if !is_new {
                self.hub.send(member, Out::MessageEdited(built.clone()));
                continue;
            }
            self.hub.send(member, Out::MessageCreated(built.clone()));
            if member != author {
                let changed = UnreadChanged {
                    channel_id: channel.to_string(),
                    unread_count,
                    total_unread,
                };
                self.hub.send(member, Out::Unread(changed));
            }
        }
        Ok(())
    }
}

/// The next client frame, or None once the connection is over.
async fn next_frame(socket: &mut WebSocket) -> Option<Result<In, Status>> {
    loop {
        let text = match socket.recv().await?.ok()? {
            Wire::Text(text) => text,
            Wire::Close(_) => return None,
            // Protocol pings are answered by the library.
            _ => continue,
        };
        let frame = serde_json::from_str::<ClientFrame>(&text)
            .ok()
            .and_then(|f| f.frame)
            .ok_or_else(|| Status::invalid_argument("not a valid frame"));
        return Some(frame);
    }
}

async fn write(socket: &mut WebSocket, frame: ServerFrame) -> Result<(), axum::Error> {
    let text = serde_json::to_string(&frame).map_err(axum::Error::new)?;
    socket.send(Wire::Text(text.into())).await
}

/// When a token that has already been verified runs out.
fn expiry(token: &str) -> Result<Instant, Status> {
    #[derive(Deserialize)]
    struct Expiry {
        exp: u64,
    }
    // Reading without checking is safe only because `caller` verified this token first.
    let claims = jsonwebtoken::dangerous::insecure_decode::<Expiry>(token)
        .map_err(|_| Status::unauthenticated("invalid or expired token"))?
        .claims;
    let end = UNIX_EPOCH + Duration::from_secs(claims.exp);
    let left = end.duration_since(SystemTime::now()).unwrap_or_default();
    Ok(Instant::now() + left)
}

fn check_body(body: &str) -> Result<(), Status> {
    if body.trim().is_empty() || body.chars().count() > MAX_BODY || body.contains('\0') {
        return Err(Status::invalid_argument(
            "a message must be 1 to 4000 characters",
        ));
    }
    Ok(())
}

fn ids(raw: &[String]) -> Result<Vec<Uuid>, Status> {
    if raw.len() > 50 {
        return Err(Status::invalid_argument("too many mentions"));
    }
    raw.iter().map(|id| parse(id)).collect()
}

fn refused(e: Refused) -> Status {
    match e {
        Refused::NotFound => Status::not_found("no such channel or message"),
        Refused::Archived => Status::failed_precondition("this channel is archived"),
        Refused::PeerInactive => Status::failed_precondition("that member is not active"),
        Refused::NotAllowed => Status::permission_denied("you cannot change this message"),
        Refused::Duplicate => Status::already_exists("that client_msg_id is taken"),
        Refused::Database(e) => internal(e),
    }
}

fn plain(e: Status) -> (Status, String) {
    (e, String::new())
}

fn failure(e: Status, client_msg_id: &str) -> ServerFrame {
    ServerFrame {
        frame: Some(Out::Error(Error {
            code: format!("{:?}", e.code()),
            message: e.message().to_string(),
            client_msg_id: client_msg_id.to_string(),
        })),
    }
}

#[cfg(test)]
mod tests {
    use serde_json::json;

    use super::*;

    #[test]
    fn frames_use_the_protobuf_json_form() {
        let text = json!({"sendMessage": {"channelId": "c", "clientMsgId": "m1", "bodyMd": "hi"}});
        let frame: ClientFrame = serde_json::from_value(text).unwrap();
        assert!(matches!(frame.frame, Some(In::SendMessage(m)) if m.body_md == "hi"));

        let reply = failure(refused(Refused::Archived), "m1");
        assert_eq!(
            serde_json::to_value(reply).unwrap(),
            json!({"error": {"code": "FailedPrecondition",
                "message": "this channel is archived", "clientMsgId": "m1"}})
        );
    }

    #[test]
    fn message_text_is_limited_by_characters() {
        assert!(check_body(&"é".repeat(MAX_BODY)).is_ok());
        assert!(check_body(&"a".repeat(MAX_BODY + 1)).is_err());
        assert!(check_body("  \n ").is_err());
    }
}
