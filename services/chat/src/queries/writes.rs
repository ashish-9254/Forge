//! Changes made by members: sending, editing and deleting messages. The changes expect to
//! run inside a transaction, and lock the channel so that sequence numbers, retries and
//! archiving cannot race.

use sqlx::PgConnection;
use uuid::Uuid;

use super::MessageRow;

#[derive(Debug)]
pub enum Refused {
    /// Missing, or not visible to the caller.
    NotFound,
    Archived,
    PeerInactive,
    NotAllowed,
    /// The client_msg_id already belongs to someone else's message.
    Duplicate,
    Database(sqlx::Error),
}

impl From<sqlx::Error> for Refused {
    fn from(e: sqlx::Error) -> Self {
        Self::Database(e)
    }
}

pub struct Sent {
    pub message_id: Uuid,
    pub seq: i64,
    /// False for a retry of a message that was already stored.
    pub is_new: bool,
}

/// Whether the channel is archived, for someone who can see it.
async fn lock(db: &mut PgConnection, member: Uuid, channel: Uuid) -> Result<bool, Refused> {
    sqlx::query_scalar(
        "select c.archived_at is not null from channels c
         join channel_members m
           on m.channel_id = c.id and m.member_id = $1 and m.left_at is null
         where c.id = $2
         for update of c",
    )
    .bind(member)
    .bind(channel)
    .fetch_optional(db)
    .await?
    .ok_or(Refused::NotFound)
}

/// Only people in the channel can be mentioned; other ids are dropped.
async fn mention(
    db: &mut PgConnection,
    message: Uuid,
    channel: Uuid,
    ids: &[Uuid],
) -> sqlx::Result<()> {
    sqlx::query(
        "insert into message_mentions (message_id, member_id)
         select $1, member_id from channel_members
         where channel_id = $2 and member_id = any($3) and left_at is null",
    )
    .bind(message)
    .bind(channel)
    .bind(ids)
    .execute(db)
    .await?;
    Ok(())
}

pub async fn send(
    db: &mut PgConnection,
    author: Uuid,
    channel: Uuid,
    client_msg_id: &str,
    body: &str,
    mentions: &[Uuid],
) -> Result<Sent, Refused> {
    let archived = lock(db, author, channel).await?;
    let earlier: Option<(Uuid, i64, Option<Uuid>)> = sqlx::query_as(
        "select id, seq, author_id from messages where channel_id = $1 and client_msg_id = $2",
    )
    .bind(channel)
    .bind(client_msg_id)
    .fetch_optional(&mut *db)
    .await?;
    if let Some((message_id, seq, by)) = earlier {
        if by != Some(author) {
            return Err(Refused::Duplicate);
        }
        return Ok(Sent {
            message_id,
            seq,
            is_new: false,
        });
    }
    if archived {
        return Err(Refused::Archived);
    }
    let peer_inactive: bool = sqlx::query_scalar(
        "select exists (
             select 1 from channels c
             join channel_members m on m.channel_id = c.id and m.member_id <> $2
             join member_cache p on p.member_id = m.member_id and not p.active
             where c.id = $1 and c.kind = 'dm')",
    )
    .bind(channel)
    .bind(author)
    .fetch_one(&mut *db)
    .await?;
    if peer_inactive {
        return Err(Refused::PeerInactive);
    }

    let seq: i64 = sqlx::query_scalar(
        "update channels set last_seq = last_seq + 1 where id = $1 returning last_seq",
    )
    .bind(channel)
    .fetch_one(&mut *db)
    .await?;
    let message_id = Uuid::new_v4();
    sqlx::query(
        "insert into messages (id, channel_id, seq, kind, author_id, body_md, client_msg_id)
         values ($1, $2, $3, 'user', $4, $5, $6)",
    )
    .bind(message_id)
    .bind(channel)
    .bind(seq)
    .bind(author)
    .bind(body)
    .bind(client_msg_id)
    .execute(&mut *db)
    .await?;
    mention(db, message_id, channel, mentions).await?;
    // Writing in a channel means the author has read it.
    sqlx::query(
        "update channel_members set last_read_seq = $3 where channel_id = $1 and member_id = $2",
    )
    .bind(channel)
    .bind(author)
    .bind(seq)
    .execute(db)
    .await?;
    Ok(Sent {
        message_id,
        seq,
        is_new: true,
    })
}

/// The channel, author and deleted flag of a message the caller can see, with the channel
/// locked and not archived.
async fn open_message(
    db: &mut PgConnection,
    member: Uuid,
    message: Uuid,
) -> Result<(Uuid, Option<Uuid>, bool), Refused> {
    let channel: Uuid = sqlx::query_scalar("select channel_id from messages where id = $1")
        .bind(message)
        .fetch_optional(&mut *db)
        .await?
        .ok_or(Refused::NotFound)?;
    if lock(db, member, channel).await? {
        return Err(Refused::Archived);
    }
    let (author, deleted) =
        sqlx::query_as("select author_id, deleted_at is not null from messages where id = $1")
            .bind(message)
            .fetch_one(db)
            .await?;
    Ok((channel, author, deleted))
}

/// Only the author may edit. Returns the channel.
pub async fn edit(
    db: &mut PgConnection,
    member: Uuid,
    message: Uuid,
    body: &str,
    mentions: &[Uuid],
) -> Result<Uuid, Refused> {
    let (channel, author, deleted) = open_message(db, member, message).await?;
    if deleted {
        return Err(Refused::NotFound);
    }
    if author != Some(member) {
        return Err(Refused::NotAllowed);
    }
    sqlx::query("update messages set body_md = $2, edited_at = now() where id = $1")
        .bind(message)
        .bind(body)
        .execute(&mut *db)
        .await?;
    sqlx::query("delete from message_mentions where message_id = $1")
        .bind(message)
        .execute(&mut *db)
        .await?;
    mention(db, message, channel, mentions).await?;
    Ok(channel)
}

/// The author or an Admin may delete. The row stays and the text is blanked. Returns the
/// channel, or None if it was already deleted.
pub async fn delete(
    db: &mut PgConnection,
    member: Uuid,
    is_admin: bool,
    message: Uuid,
) -> Result<Option<Uuid>, Refused> {
    let (channel, author, deleted) = open_message(db, member, message).await?;
    if author != Some(member) && !is_admin {
        return Err(Refused::NotAllowed);
    }
    if deleted {
        return Ok(None);
    }
    sqlx::query("update messages set body_md = '', deleted_at = now() where id = $1")
        .bind(message)
        .execute(&mut *db)
        .await?;
    for sql in [
        "delete from message_mentions where message_id = $1",
        "delete from message_task_links where message_id = $1",
    ] {
        sqlx::query(sql).bind(message).execute(&mut *db).await?;
    }
    Ok(Some(channel))
}

/// One message, for pushing to open connections.
pub async fn message(db: &mut PgConnection, id: Uuid) -> sqlx::Result<MessageRow> {
    sqlx::query_as(
        "select id, channel_id, seq, kind, author_id,
                case when deleted_at is null then body_md else '' end as body_md,
                (extract(epoch from created_at) * 1000000)::bigint as created_us,
                (extract(epoch from edited_at) * 1000000)::bigint as edited_us,
                deleted_at is not null as deleted
         from messages where id = $1",
    )
    .bind(id)
    .fetch_one(db)
    .await
}

/// Who should be told about a change in a channel right now, with their unread count there
/// and in total.
pub async fn audience(db: &mut PgConnection, channel: Uuid) -> sqlx::Result<Vec<(Uuid, i64, i64)>> {
    sqlx::query_as(
        "select m.member_id, c.last_seq - m.last_read_seq,
                (select sum(c2.last_seq - m2.last_read_seq)::bigint
                   from channel_members m2 join channels c2 on c2.id = m2.channel_id
                  where m2.member_id = m.member_id and m2.left_at is null)
         from channel_members m
         join channels c on c.id = m.channel_id
         where m.channel_id = $1 and m.left_at is null
           and not exists (select 1 from member_cache p
                            where p.member_id = m.member_id and not p.active)",
    )
    .bind(channel)
    .fetch_all(db)
    .await
}

#[cfg(test)]
mod tests {
    use sqlx::{PgPool, Postgres, Transaction};

    use super::*;
    use crate::store;

    async fn tx() -> Transaction<'static, Postgres> {
        let url = crate::config::Config::load().db_url;
        let pool = PgPool::connect(&url).await.expect("is chat-db running?");
        sqlx::migrate!().run(&pool).await.expect("migrate");
        pool.begin().await.expect("begin")
    }

    /// A project room holding these members: (project, channel).
    async fn room(db: &mut PgConnection, members: &[Uuid]) -> (Uuid, Uuid) {
        let project = Uuid::new_v4();
        for member in members {
            store::join_project(db, project, *member).await.unwrap();
        }
        let channel = sqlx::query_scalar("select id from channels where project_id = $1")
            .bind(project)
            .fetch_one(db)
            .await
            .unwrap();
        (project, channel)
    }

    #[tokio::test]
    async fn a_retry_stores_one_message_and_only_members_are_mentioned() {
        let mut tx = tx().await;
        let (aman, riya, stranger) = (Uuid::new_v4(), Uuid::new_v4(), Uuid::new_v4());
        let (_, channel) = room(&mut tx, &[aman, riya]).await;

        let first = send(&mut tx, aman, channel, "m1", "hi", &[riya, stranger])
            .await
            .unwrap();
        let again = send(&mut tx, aman, channel, "m1", "hi", &[]).await.unwrap();
        assert!(first.is_new && !again.is_new);
        assert_eq!((first.message_id, first.seq), (again.message_id, 1));
        let taken = send(&mut tx, riya, channel, "m1", "mine", &[]).await;
        assert!(matches!(taken, Err(Refused::Duplicate)));
        let outside = send(&mut tx, stranger, channel, "m2", "hi", &[]).await;
        assert!(matches!(outside, Err(Refused::NotFound)));

        let mentioned: Vec<Uuid> =
            sqlx::query_scalar("select member_id from message_mentions where message_id = $1")
                .bind(first.message_id)
                .fetch_all(&mut *tx)
                .await
                .unwrap();
        assert_eq!(mentioned, vec![riya]);

        let mut unread = audience(&mut tx, channel).await.unwrap();
        unread.sort_by_key(|row| row.1);
        assert_eq!(unread, vec![(aman, 0, 0), (riya, 1, 1)]);
    }

    #[tokio::test]
    async fn only_the_author_edits_and_the_author_or_an_admin_deletes() {
        let mut tx = tx().await;
        let (aman, riya) = (Uuid::new_v4(), Uuid::new_v4());
        let (_, channel) = room(&mut tx, &[aman, riya]).await;
        let id = send(&mut tx, aman, channel, "m1", "hi", &[])
            .await
            .unwrap()
            .message_id;

        let other = edit(&mut tx, riya, id, "changed", &[]).await;
        assert!(matches!(other, Err(Refused::NotAllowed)));
        let other = delete(&mut tx, riya, false, id).await;
        assert!(matches!(other, Err(Refused::NotAllowed)));
        assert_eq!(
            edit(&mut tx, aman, id, "hello", &[]).await.unwrap(),
            channel
        );

        let removed = delete(&mut tx, riya, true, id).await.unwrap();
        assert_eq!(removed, Some(channel));
        assert_eq!(delete(&mut tx, aman, false, id).await.unwrap(), None);
        let body: String = sqlx::query_scalar("select body_md from messages where id = $1")
            .bind(id)
            .fetch_one(&mut *tx)
            .await
            .unwrap();
        assert_eq!(body, "");
        let gone = edit(&mut tx, aman, id, "back", &[]).await;
        assert!(matches!(gone, Err(Refused::NotFound)));
    }

    #[tokio::test]
    async fn archived_rooms_are_read_only_and_leavers_hear_nothing() {
        let mut tx = tx().await;
        let (aman, riya) = (Uuid::new_v4(), Uuid::new_v4());
        let (project, channel) = room(&mut tx, &[aman, riya]).await;

        store::leave_project(&mut tx, project, riya).await.unwrap();
        let heard = audience(&mut tx, channel).await.unwrap();
        assert_eq!(heard.len(), 1);
        let left = send(&mut tx, riya, channel, "m1", "hi", &[]).await;
        assert!(matches!(left, Err(Refused::NotFound)));

        store::set_archived(&mut tx, project, true).await.unwrap();
        let closed = send(&mut tx, aman, channel, "m2", "hi", &[]).await;
        assert!(matches!(closed, Err(Refused::Archived)));
    }
}
