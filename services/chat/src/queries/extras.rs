//! SQL for task links and bot posts.

use sqlx::PgConnection;
use uuid::Uuid;

pub async fn save_link(
    db: &mut PgConnection,
    message: Uuid,
    key: &str,
    task: Uuid,
) -> sqlx::Result<()> {
    sqlx::query(
        "insert into message_task_links (message_id, task_key, task_id) values ($1, $2, $3)
         on conflict (message_id, task_key) do update set task_id = excluded.task_id",
    )
    .bind(message)
    .bind(key)
    .bind(task)
    .execute(db)
    .await?;
    Ok(())
}

/// A project's room, and whether it is archived. `project` is an id, or a key such as CHK.
/// Chat learns a project's key from its task threads, so a key works once it has a task.
pub async fn room(db: &mut PgConnection, project: &str) -> sqlx::Result<Option<(Uuid, bool)>> {
    let id = Uuid::parse_str(project).ok();
    sqlx::query_as(
        "select id, archived_at is not null from channels
         where kind = 'project'
           and project_id = coalesce($1, (select project_id from channels
                                          where split_part(task_key, '-', 1) = upper($2)
                                          limit 1))",
    )
    .bind(id)
    .bind(project)
    .fetch_optional(db)
    .await
}

/// Adds a bot's message and returns its id. A bot does not need to be in the room.
pub async fn post(
    db: &mut PgConnection,
    channel: Uuid,
    author: Uuid,
    body: &str,
) -> sqlx::Result<Uuid> {
    let id = Uuid::new_v4();
    sqlx::query(
        "with next as (
             update channels set last_seq = last_seq + 1 where id = $2 returning last_seq)
         insert into messages (id, channel_id, seq, kind, author_id, body_md)
         select $1, $2, last_seq, 'user', $3, $4 from next",
    )
    .bind(id)
    .bind(channel)
    .bind(author)
    .bind(body)
    .execute(db)
    .await?;
    Ok(id)
}

#[cfg(test)]
mod tests {
    use sqlx::PgPool;

    use super::*;
    use crate::store;

    #[tokio::test]
    async fn a_room_is_found_by_id_or_key_and_takes_a_bot_message() {
        let url = crate::config::Config::load().db_url;
        let pool = PgPool::connect(&url).await.expect("is chat-db running?");
        sqlx::migrate!().run(&pool).await.expect("migrate");
        let mut tx = pool.begin().await.expect("begin");

        let project = Uuid::new_v4();
        // A key nothing else in the database uses.
        let key = format!("T{}", &project.simple().to_string()[..8]).to_uppercase();
        store::create_thread(
            &mut tx,
            project,
            Uuid::new_v4(),
            &format!("{key}-1"),
            "Draw",
        )
        .await
        .unwrap();

        let by_id = room(&mut tx, &project.to_string()).await.unwrap();
        let by_key = room(&mut tx, &key.to_lowercase()).await.unwrap();
        assert_eq!(by_id, by_key);
        let (channel, archived) = by_id.unwrap();
        assert!(!archived);
        assert!(room(&mut tx, "NOPE").await.unwrap().is_none());

        post(&mut tx, channel, Uuid::new_v4(), "Good morning")
            .await
            .unwrap();
        let seq: i64 = sqlx::query_scalar("select last_seq from channels where id = $1")
            .bind(channel)
            .fetch_one(&mut *tx)
            .await
            .unwrap();
        assert_eq!(seq, 1);
    }
}
