//! The only SQL in Chat. Every function takes a connection, so the caller decides the
//! transaction.

use sqlx::PgConnection;
use uuid::Uuid;

use crate::contracts::identity::{MemberKind, MemberSummary};

/// True the first time an event id is seen, false for a repeat.
pub async fn mark_processed(db: &mut PgConnection, event_id: &str) -> sqlx::Result<bool> {
    let done =
        sqlx::query("insert into processed_events (event_id) values ($1) on conflict do nothing")
            .bind(event_id)
            .execute(db)
            .await?;
    Ok(done.rows_affected() == 1)
}

/// Saves a member unless the cache already holds the same or a newer version. A member
/// the cache now calls inactive loses access to every channel.
pub async fn save_member(db: &mut PgConnection, id: Uuid, m: &MemberSummary) -> sqlx::Result<()> {
    let kind = if m.kind() == MemberKind::Bot {
        "bot"
    } else {
        "human"
    };
    sqlx::query(
        "insert into member_cache (member_id, display_name, avatar_url, active, kind, version)
         values ($1, $2, nullif($3, ''), $4, $5, $6)
         on conflict (member_id) do update set
             display_name = excluded.display_name, avatar_url = excluded.avatar_url,
             active = excluded.active, kind = excluded.kind, version = excluded.version,
             updated_at = now()
         where member_cache.version < excluded.version",
    )
    .bind(id)
    .bind(&m.display_name)
    .bind(&m.avatar_url)
    .bind(m.active)
    .bind(kind)
    .bind(m.version)
    .execute(&mut *db)
    .await?;
    sqlx::query(
        "update channel_members set left_at = now()
         where member_id = $1 and left_at is null
           and exists (select 1 from member_cache where member_id = $1 and not active)",
    )
    .bind(id)
    .execute(db)
    .await?;
    Ok(())
}

/// Makes sure the project has a room. The placeholder name lasts only if an event about
/// the project arrives before project.created.
async fn ensure_room(db: &mut PgConnection, project: Uuid) -> sqlx::Result<()> {
    sqlx::query(
        "insert into channels (id, kind, project_id, name) values ($1, 'project', $2, 'Project')
         on conflict (project_id) where kind = 'project' do nothing",
    )
    .bind(Uuid::new_v4())
    .bind(project)
    .execute(db)
    .await?;
    Ok(())
}

pub async fn name_room(db: &mut PgConnection, project: Uuid, name: &str) -> sqlx::Result<()> {
    ensure_room(db, project).await?;
    sqlx::query("update channels set name = $2 where project_id = $1 and kind = 'project'")
        .bind(project)
        .bind(name)
        .execute(db)
        .await?;
    Ok(())
}

/// Archives or reopens the project's room and all its task threads.
pub async fn set_archived(
    db: &mut PgConnection,
    project: Uuid,
    archived: bool,
) -> sqlx::Result<()> {
    sqlx::query(
        "update channels
         set archived_at = case when $2 then coalesce(archived_at, now()) end
         where project_id = $1",
    )
    .bind(project)
    .bind(archived)
    .execute(db)
    .await?;
    Ok(())
}

/// Puts a project member in the room and every thread. Someone coming back starts with
/// nothing unread; a repeated add leaves the read position alone. A channel they had
/// joined as an Admin now belongs to them as a member.
pub async fn join_project(db: &mut PgConnection, project: Uuid, member: Uuid) -> sqlx::Result<()> {
    ensure_room(db, project).await?;
    sqlx::query(
        "insert into channel_members (channel_id, member_id, last_read_seq)
         select id, $2, last_seq from channels
         where project_id = $1
           and not exists (select 1 from member_cache where member_id = $2 and not active)
         on conflict (channel_id, member_id) do update
             set left_at = null, joined_as_admin = false,
                 joined_at = case when channel_members.left_at is null
                                  then channel_members.joined_at else now() end,
                 last_read_seq = case when channel_members.left_at is null
                                      then channel_members.last_read_seq
                                      else excluded.last_read_seq end
             where channel_members.left_at is not null or channel_members.joined_as_admin",
    )
    .bind(project)
    .bind(member)
    .execute(db)
    .await?;
    Ok(())
}

pub async fn leave_project(db: &mut PgConnection, project: Uuid, member: Uuid) -> sqlx::Result<()> {
    sqlx::query(
        "update channel_members set left_at = now()
         where member_id = $2 and left_at is null
           and channel_id in (select id from channels where project_id = $1)",
    )
    .bind(project)
    .bind(member)
    .execute(db)
    .await?;
    Ok(())
}

/// Creates the task's thread and puts everyone now in the project room into it.
pub async fn create_thread(
    db: &mut PgConnection,
    project: Uuid,
    task: Uuid,
    key: &str,
    title: &str,
) -> sqlx::Result<()> {
    ensure_room(db, project).await?;
    sqlx::query(
        "insert into channels (id, kind, project_id, task_id, task_key, name, archived_at)
         select $1, 'task', $2, $3, $4, $5, archived_at from channels
         where project_id = $2 and kind = 'project'
         on conflict (task_id) where kind = 'task' do nothing",
    )
    .bind(Uuid::new_v4())
    .bind(project)
    .bind(task)
    .bind(key)
    .bind(format!("{key} {title}"))
    .execute(&mut *db)
    .await?;
    sqlx::query(
        "insert into channel_members (channel_id, member_id, joined_as_admin)
         select thread.id, m.member_id, m.joined_as_admin
         from channels thread
         join channels room on room.project_id = thread.project_id and room.kind = 'project'
         join channel_members m on m.channel_id = room.id and m.left_at is null
         where thread.task_id = $1 and thread.kind = 'task'
         on conflict do nothing",
    )
    .bind(task)
    .execute(db)
    .await?;
    Ok(())
}

pub async fn rename_thread(
    db: &mut PgConnection,
    task: Uuid,
    key: &str,
    title: &str,
) -> sqlx::Result<()> {
    sqlx::query("update channels set name = $2 where task_id = $1 and kind = 'task'")
        .bind(task)
        .bind(format!("{key} {title}"))
        .execute(db)
        .await?;
    Ok(())
}
