//! The SQL behind the gRPC calls. A channel is visible to someone only while they have a
//! channel_members row with no left_at, and every read here goes through that rule.

use std::collections::HashMap;

use sqlx::{FromRow, PgConnection};
use uuid::Uuid;

use crate::contracts::identity::{MemberKind, MemberSummary};

pub mod admin;
pub mod events;
pub mod extras;
pub mod presence;
pub mod writes;

#[derive(FromRow)]
pub struct ChannelRow {
    pub id: Uuid,
    pub kind: String,
    pub project_id: Option<Uuid>,
    pub task_id: Option<Uuid>,
    pub task_key: Option<String>,
    pub name: String,
    pub dm_peer: Option<Uuid>,
    pub last_seq: i64,
    pub unread: i64,
    pub last_message_us: Option<i64>,
    pub archived: bool,
}

/// Narrows a channel list. An empty filter means everything the member belongs to.
#[derive(Default)]
pub struct Filter {
    pub id: Option<Uuid>,
    pub kind: Option<&'static str>,
    pub project_id: Option<Uuid>,
    pub task_id: Option<Uuid>,
}

#[derive(FromRow)]
pub struct MessageRow {
    pub id: Uuid,
    pub channel_id: Uuid,
    pub seq: i64,
    pub kind: String,
    pub author_id: Option<Uuid>,
    pub body_md: String,
    pub created_us: i64,
    pub edited_us: Option<i64>,
    pub deleted: bool,
}

pub async fn channels(
    db: &mut PgConnection,
    member: Uuid,
    filter: Filter,
) -> sqlx::Result<Vec<ChannelRow>> {
    sqlx::query_as(
        "select c.id, c.kind, c.project_id, c.task_id, c.task_key, c.name,
                (select o.member_id from channel_members o
                  where c.kind = 'dm' and o.channel_id = c.id and o.member_id <> $1) as dm_peer,
                c.last_seq, c.last_seq - m.last_read_seq as unread,
                (select (extract(epoch from x.created_at) * 1000000)::bigint from messages x
                  where x.channel_id = c.id and x.seq = c.last_seq) as last_message_us,
                c.archived_at is not null as archived
         from channels c
         join channel_members m
           on m.channel_id = c.id and m.member_id = $1 and m.left_at is null
         where ($2::uuid is null or c.id = $2)
           and ($3::text is null or c.kind = $3)
           and ($4::uuid is null or c.project_id = $4)
           and ($5::uuid is null or c.task_id = $5)
         order by last_message_us desc nulls last, c.name, c.id",
    )
    .bind(member)
    .bind(filter.id)
    .bind(filter.kind)
    .bind(filter.project_id)
    .bind(filter.task_id)
    .fetch_all(db)
    .await
}

/// One page of history, oldest first, and whether there is more before it.
pub async fn messages(
    db: &mut PgConnection,
    channel: Uuid,
    before_seq: i64,
    limit: i64,
) -> sqlx::Result<(Vec<MessageRow>, bool)> {
    let mut rows: Vec<MessageRow> = sqlx::query_as(
        "select id, channel_id, seq, kind, author_id,
                case when deleted_at is null then body_md else '' end as body_md,
                (extract(epoch from created_at) * 1000000)::bigint as created_us,
                (extract(epoch from edited_at) * 1000000)::bigint as edited_us,
                deleted_at is not null as deleted
         from messages
         where channel_id = $1 and ($2 = 0 or seq < $2)
         order by seq desc
         limit $3",
    )
    .bind(channel)
    .bind(before_seq)
    .bind(limit + 1)
    .fetch_all(db)
    .await?;
    let has_more = rows.len() as i64 > limit;
    rows.truncate(limit as usize);
    rows.reverse();
    Ok((rows, has_more))
}

pub async fn mentions(db: &mut PgConnection, ids: &[Uuid]) -> sqlx::Result<Vec<(Uuid, Uuid)>> {
    sqlx::query_as(
        "select message_id, member_id from message_mentions
         where message_id = any($1) order by member_id",
    )
    .bind(ids)
    .fetch_all(db)
    .await
}

pub async fn task_links(
    db: &mut PgConnection,
    ids: &[Uuid],
) -> sqlx::Result<Vec<(Uuid, String, Option<Uuid>)>> {
    sqlx::query_as(
        "select message_id, task_key, task_id from message_task_links
         where message_id = any($1) order by task_key",
    )
    .bind(ids)
    .fetch_all(db)
    .await
}

/// Moves the read position forward, never back and never past the last message.
/// False if the member cannot see the channel.
pub async fn mark_read(
    db: &mut PgConnection,
    member: Uuid,
    channel: Uuid,
    seq: i64,
) -> sqlx::Result<bool> {
    let done = sqlx::query(
        "update channel_members m
         set last_read_seq = greatest(m.last_read_seq, least($3, c.last_seq))
         from channels c
         where c.id = m.channel_id and m.channel_id = $2 and m.member_id = $1
           and m.left_at is null",
    )
    .bind(member)
    .bind(channel)
    .bind(seq)
    .execute(db)
    .await?;
    Ok(done.rows_affected() == 1)
}

/// Adds an Admin to a project room or task thread, with nothing unread. Never to a DM, and
/// not once Chat has heard that they are no longer an Admin.
pub async fn join(db: &mut PgConnection, member: Uuid, channel: Uuid) -> sqlx::Result<()> {
    sqlx::query(
        "insert into channel_members (channel_id, member_id, last_read_seq, joined_as_admin)
         select id, $1, last_seq, true from channels
         where id = $2 and kind <> 'dm'
           and not exists (select 1 from admin_standing where member_id = $1 and not is_admin)
         on conflict (channel_id, member_id) do update
             set left_at = null, joined_at = now(), last_read_seq = excluded.last_read_seq,
                 joined_as_admin = true
             where channel_members.left_at is not null",
    )
    .bind(member)
    .bind(channel)
    .execute(db)
    .await?;
    Ok(())
}

/// Finds or creates the one DM channel of two members. Run it inside a transaction.
pub async fn open_dm(db: &mut PgConnection, a: Uuid, b: Uuid) -> sqlx::Result<Uuid> {
    let key = format!("{}:{}", a.min(b), a.max(b));
    sqlx::query(
        "insert into channels (id, kind, name, dm_key) values ($1, 'dm', 'Direct message', $2)
         on conflict (dm_key) do nothing",
    )
    .bind(Uuid::new_v4())
    .bind(&key)
    .execute(&mut *db)
    .await?;
    let channel: Uuid = sqlx::query_scalar("select id from channels where dm_key = $1")
        .bind(&key)
        .fetch_one(&mut *db)
        .await?;
    sqlx::query(
        "insert into channel_members (channel_id, member_id) values ($1, $2), ($1, $3)
         on conflict (channel_id, member_id) do update set left_at = null",
    )
    .bind(channel)
    .bind(a)
    .bind(b)
    .execute(db)
    .await?;
    Ok(channel)
}

pub async fn members(
    db: &mut PgConnection,
    ids: &[Uuid],
) -> sqlx::Result<HashMap<Uuid, MemberSummary>> {
    let rows: Vec<(Uuid, String, Option<String>, bool, String, i64)> = sqlx::query_as(
        "select member_id, display_name, avatar_url, active, kind, version
         from member_cache where member_id = any($1)",
    )
    .bind(ids)
    .fetch_all(db)
    .await?;
    Ok(rows
        .into_iter()
        .map(|(id, display_name, avatar, active, kind, version)| {
            let kind = if kind == "bot" {
                MemberKind::Bot
            } else {
                MemberKind::Human
            };
            let member = MemberSummary {
                id: id.to_string(),
                display_name,
                avatar_url: avatar.unwrap_or_default(),
                active,
                kind: kind as i32,
                version,
            };
            (id, member)
        })
        .collect())
}

#[cfg(test)]
mod tests;
