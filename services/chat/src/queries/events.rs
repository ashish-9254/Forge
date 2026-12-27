//! SQL the event handler needs to post system messages and to know whom to tell.

use sqlx::PgConnection;
use uuid::Uuid;

pub async fn project_channels(db: &mut PgConnection, project: Uuid) -> sqlx::Result<Vec<Uuid>> {
    sqlx::query_scalar("select id from channels where project_id = $1")
        .bind(project)
        .fetch_all(db)
        .await
}

/// The project's channels this member can currently see.
pub async fn member_channels(
    db: &mut PgConnection,
    project: Uuid,
    member: Uuid,
) -> sqlx::Result<Vec<Uuid>> {
    sqlx::query_scalar(
        "select c.id from channels c
         join channel_members m
           on m.channel_id = c.id and m.member_id = $2 and m.left_at is null
         where c.project_id = $1",
    )
    .bind(project)
    .bind(member)
    .fetch_all(db)
    .await
}

pub async fn thread(db: &mut PgConnection, task: Uuid) -> sqlx::Result<Option<Uuid>> {
    sqlx::query_scalar("select id from channels where task_id = $1 and kind = 'task'")
        .bind(task)
        .fetch_optional(db)
        .await
}

/// Chat has no token while handling an event, so only the cache can name someone.
pub async fn name(db: &mut PgConnection, member: Uuid) -> sqlx::Result<String> {
    let found: Option<String> =
        sqlx::query_scalar("select display_name from member_cache where member_id = $1")
            .bind(member)
            .fetch_optional(db)
            .await?;
    Ok(found.unwrap_or_else(|| "Someone".into()))
}

/// Adds a message with no author to the task's thread: (channel, message).
pub async fn system_message(
    db: &mut PgConnection,
    task: Uuid,
    actor: Uuid,
    body: &str,
) -> sqlx::Result<Option<(Uuid, Uuid)>> {
    let next: Option<(Uuid, i64)> = sqlx::query_as(
        "update channels set last_seq = last_seq + 1
         where task_id = $1 and kind = 'task'
         returning id, last_seq",
    )
    .bind(task)
    .fetch_optional(&mut *db)
    .await?;
    let Some((channel, seq)) = next else {
        return Ok(None);
    };
    let message = Uuid::new_v4();
    sqlx::query(
        "insert into messages (id, channel_id, seq, kind, body_md)
         values ($1, $2, $3, 'system', $4)",
    )
    .bind(message)
    .bind(channel)
    .bind(seq)
    .bind(body)
    .execute(&mut *db)
    .await?;
    // The person who did it gets no badge, unless they were already behind.
    sqlx::query(
        "update channel_members set last_read_seq = $3
         where channel_id = $1 and member_id = $2 and last_read_seq = $3 - 1",
    )
    .bind(channel)
    .bind(actor)
    .bind(seq)
    .execute(db)
    .await?;
    Ok(Some((channel, message)))
}

#[cfg(test)]
mod tests {
    use sqlx::PgPool;

    use crate::contracts::events::{self as ev, EventEnvelope, event_envelope::Payload};
    use crate::handler::{Notice, apply};
    use crate::store;

    use super::*;

    fn event(payload: Payload) -> EventEnvelope {
        EventEnvelope {
            event_id: Uuid::new_v4().to_string(),
            payload: Some(payload),
            ..Default::default()
        }
    }

    #[tokio::test]
    async fn task_events_post_into_the_thread_and_removal_is_announced() {
        let url = crate::config::Config::load().db_url;
        let pool = PgPool::connect(&url).await.expect("is chat-db running?");
        sqlx::migrate!().run(&pool).await.expect("migrate");
        let mut tx = pool.begin().await.expect("begin");

        let (project, task, aman) = (Uuid::new_v4(), Uuid::new_v4(), Uuid::new_v4());
        store::join_project(&mut tx, project, aman).await.unwrap();
        store::create_thread(&mut tx, project, task, "CHK-1", "Draw")
            .await
            .unwrap();
        let moved = event(Payload::TaskStateChanged(ev::TaskStateChanged {
            task_id: task.to_string(),
            key: "CHK-1".into(),
            from_state: "todo".into(),
            to_state: "in_progress".into(),
            actor_id: aman.to_string(),
            ..Default::default()
        }));

        let notices = apply(&mut tx, &moved).await.unwrap();
        assert!(matches!(notices[..], [Notice::Message { .. }]));
        assert!(apply(&mut tx, &moved).await.unwrap().is_empty()); // a redelivery
        let thread = thread(&mut tx, task).await.unwrap().unwrap();
        let rows: Vec<(String, String)> =
            sqlx::query_as("select kind, body_md from messages where channel_id = $1")
                .bind(thread)
                .fetch_all(&mut *tx)
                .await
                .unwrap();
        let text = "Someone moved CHK-1 from todo to in progress";
        assert_eq!(rows, vec![("system".to_string(), text.to_string())]);

        let removed = event(Payload::ProjectMemberRemoved(ev::ProjectMemberRemoved {
            project_id: project.to_string(),
            member_id: aman.to_string(),
            role: "developer".into(),
        }));
        let notices = apply(&mut tx, &removed).await.unwrap();
        assert_eq!(notices.len(), 2); // the room and the thread
        assert!(notices.iter().all(|n| matches!(n, Notice::Lost { .. })));
    }
}
