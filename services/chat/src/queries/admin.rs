//! What losing the Admin role takes away.

use sqlx::PgConnection;
use uuid::Uuid;

/// Records whether someone is still an Admin, ignoring news older than what is stored.
/// Returns the channels this closed: those they had joined as an Admin.
pub async fn set_standing(
    db: &mut PgConnection,
    member: Uuid,
    is_admin: bool,
    version: i64,
) -> sqlx::Result<Vec<Uuid>> {
    let newer = sqlx::query(
        "insert into admin_standing (member_id, is_admin, version) values ($1, $2, $3)
         on conflict (member_id) do update
             set is_admin = excluded.is_admin, version = excluded.version
             where admin_standing.version < excluded.version",
    )
    .bind(member)
    .bind(is_admin)
    .bind(version)
    .execute(&mut *db)
    .await?;
    if newer.rows_affected() == 0 || is_admin {
        return Ok(Vec::new());
    }
    sqlx::query_scalar(
        "update channel_members set left_at = now()
         where member_id = $1 and left_at is null and joined_as_admin
         returning channel_id",
    )
    .bind(member)
    .fetch_all(db)
    .await
}

#[cfg(test)]
mod tests {
    use sqlx::PgPool;

    use super::*;
    use crate::queries::{Filter, channels, join};
    use crate::store;

    async fn visible(db: &mut PgConnection, member: Uuid) -> Vec<Uuid> {
        let rows = channels(db, member, Filter::default()).await.unwrap();
        let mut ids: Vec<Uuid> = rows.into_iter().filter_map(|r| r.project_id).collect();
        ids.sort();
        ids.dedup();
        ids
    }

    #[tokio::test]
    async fn a_demoted_admin_keeps_only_what_their_projects_give() {
        let url = crate::config::Config::load().db_url;
        let pool = PgPool::connect(&url).await.expect("is chat-db running?");
        sqlx::migrate!().run(&pool).await.expect("migrate");
        let mut tx = pool.begin().await.expect("begin");

        let (boss, other) = (Uuid::new_v4(), Uuid::new_v4());
        let (own, joined, later) = (Uuid::new_v4(), Uuid::new_v4(), Uuid::new_v4());
        store::join_project(&mut tx, own, boss).await.unwrap();
        for project in [joined, later] {
            store::join_project(&mut tx, project, other).await.unwrap();
            let rows = channels(&mut tx, other, Filter::default()).await.unwrap();
            let room = rows.iter().find(|r| r.project_id == Some(project)).unwrap();
            join(&mut tx, boss, room.id).await.unwrap();
        }
        // A thread made afterwards is inherited, and so is the way the room was joined.
        store::create_thread(&mut tx, joined, Uuid::new_v4(), "ADM-1", "Draw")
            .await
            .unwrap();
        // Becoming a real member of a project turns the join into ordinary membership.
        store::join_project(&mut tx, later, boss).await.unwrap();

        let closed = set_standing(&mut tx, boss, false, 5).await.unwrap();
        assert_eq!(closed.len(), 2); // the joined room and its new thread
        let mut kept = vec![own, later];
        kept.sort();
        assert_eq!(visible(&mut tx, boss).await, kept);

        join(&mut tx, boss, closed[0]).await.unwrap();
        assert_eq!(visible(&mut tx, boss).await, kept);
        assert!(
            set_standing(&mut tx, boss, true, 4)
                .await
                .unwrap()
                .is_empty()
        );
        join(&mut tx, boss, closed[0]).await.unwrap();
        assert_eq!(visible(&mut tx, boss).await, kept); // version 4 is old news
        set_standing(&mut tx, boss, true, 6).await.unwrap();
        join(&mut tx, boss, closed[0]).await.unwrap();
        assert_eq!(visible(&mut tx, boss).await.len(), 3);
    }
}
