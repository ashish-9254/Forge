//! Who is shown a member's presence: the active people who share a channel with them.

use sqlx::PgConnection;
use uuid::Uuid;

pub async fn peers(db: &mut PgConnection, member: Uuid) -> sqlx::Result<Vec<Uuid>> {
    sqlx::query_scalar(
        "select distinct o.member_id
         from channel_members m
         join channel_members o
           on o.channel_id = m.channel_id and o.member_id <> m.member_id and o.left_at is null
         where m.member_id = $1 and m.left_at is null
           and not exists (select 1 from member_cache p
                            where p.member_id = o.member_id and not p.active)",
    )
    .bind(member)
    .fetch_all(db)
    .await
}

#[cfg(test)]
mod tests {
    use sqlx::PgPool;

    use super::*;
    use crate::store;

    #[tokio::test]
    async fn only_people_sharing_a_channel_are_peers() {
        let url = crate::config::Config::load().db_url;
        let pool = PgPool::connect(&url).await.expect("is chat-db running?");
        sqlx::migrate!().run(&pool).await.expect("migrate");
        let mut tx = pool.begin().await.expect("begin");

        let (aman, riya, sana) = (Uuid::new_v4(), Uuid::new_v4(), Uuid::new_v4());
        let (chakra, other) = (Uuid::new_v4(), Uuid::new_v4());
        store::join_project(&mut tx, chakra, aman).await.unwrap();
        store::join_project(&mut tx, chakra, riya).await.unwrap();
        store::join_project(&mut tx, other, sana).await.unwrap();
        assert_eq!(peers(&mut tx, aman).await.unwrap(), vec![riya]);

        store::leave_project(&mut tx, chakra, riya).await.unwrap();
        assert!(peers(&mut tx, aman).await.unwrap().is_empty());
    }
}
