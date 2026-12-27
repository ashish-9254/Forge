//! Tells open connections what an event changed. It runs after the change has committed, so
//! a failure here loses only the live update: the next read still shows the truth.

use sqlx::PgPool;
use uuid::Uuid;

use super::{timestamp, to_channel};
use crate::contracts::chat::server_frame::Frame;
use crate::contracts::chat::{Channel, Message, MessageKind, UnreadChanged};
use crate::handler::Notice;
use crate::hub::Hub;
use crate::queries::writes;
use crate::queries::{self, Filter};

pub async fn notify(pool: &PgPool, hub: &Hub, notices: Vec<Notice>) {
    for notice in notices {
        if let Err(e) = one(pool, hub, notice).await {
            tracing::warn!(error = %e, "could not push an update");
        }
    }
}

async fn one(pool: &PgPool, hub: &Hub, notice: Notice) -> sqlx::Result<()> {
    let mut db = pool.acquire().await?;
    match notice {
        Notice::Lost { channel, member } => {
            // Only the id: a channel with no kind means "remove this from your list".
            let gone = Channel {
                id: channel.to_string(),
                ..Default::default()
            };
            hub.send(member, Frame::ChannelUpdated(gone));
        }
        Notice::Channel { channel, member } => {
            let members: Vec<Uuid> = match member {
                Some(member) => vec![member],
                None => {
                    let audience = writes::audience(&mut db, channel).await?;
                    audience.into_iter().map(|row| row.0).collect()
                }
            };
            // Built per person, because unread counts differ.
            for member in members {
                let filter = Filter {
                    id: Some(channel),
                    ..Default::default()
                };
                let mut rows = queries::channels(&mut db, member, filter).await?;
                if let Some(row) = rows.pop() {
                    hub.send(member, Frame::ChannelUpdated(to_channel(row, None)));
                }
            }
        }
        Notice::Message { channel, message } => {
            let row = writes::message(&mut db, message).await?;
            let built = Message {
                id: row.id.to_string(),
                channel_id: row.channel_id.to_string(),
                seq: row.seq,
                kind: MessageKind::System as i32,
                body_md: row.body_md,
                created_at: Some(timestamp(row.created_us)),
                ..Default::default()
            };
            for (member, unread_count, total_unread) in writes::audience(&mut db, channel).await? {
                hub.send(member, Frame::MessageCreated(built.clone()));
                if unread_count > 0 {
                    let changed = UnreadChanged {
                        channel_id: channel.to_string(),
                        unread_count,
                        total_unread,
                    };
                    hub.send(member, Frame::Unread(changed));
                }
            }
        }
    }
    Ok(())
}
