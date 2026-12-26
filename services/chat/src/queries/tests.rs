//! These need chat-db. Each test works in a transaction that is never committed.

use sqlx::{PgPool, Postgres, Transaction};

use super::*;
use crate::identity::Identity;
use crate::store;

async fn tx() -> Transaction<'static, Postgres> {
    let url = crate::config::Config::load().db_url;
    let pool = PgPool::connect(&url).await.expect("is chat-db running?");
    sqlx::migrate!().run(&pool).await.expect("migrate");
    pool.begin().await.expect("begin")
}

fn by_id(id: Uuid) -> Filter {
    Filter {
        id: Some(id),
        ..Default::default()
    }
}

/// A project room with one member in it.
async fn room(db: &mut PgConnection, member: Uuid) -> Uuid {
    let project = Uuid::new_v4();
    store::join_project(db, project, member).await.unwrap();
    let filter = Filter {
        project_id: Some(project),
        ..Default::default()
    };
    channels(db, member, filter).await.unwrap()[0].id
}

async fn say(db: &mut PgConnection, channel: Uuid, body: &str) -> Uuid {
    let id = Uuid::new_v4();
    sqlx::query(
        "with next as (update channels set last_seq = last_seq + 1 where id = $2 returning last_seq)
         insert into messages (id, channel_id, seq, kind, body_md)
         select $1, $2, last_seq, 'user', $3 from next",
    )
    .bind(id)
    .bind(channel)
    .bind(body)
    .execute(db)
    .await
    .unwrap();
    id
}

#[tokio::test]
async fn only_current_members_see_a_channel() {
    let mut tx = tx().await;
    let (aman, sana) = (Uuid::new_v4(), Uuid::new_v4());
    let id = room(&mut tx, aman).await;

    assert_eq!(channels(&mut tx, aman, by_id(id)).await.unwrap().len(), 1);
    assert!(channels(&mut tx, sana, by_id(id)).await.unwrap().is_empty());
    assert!(!mark_read(&mut tx, sana, id, 1).await.unwrap());

    join(&mut tx, sana, id).await.unwrap();
    assert_eq!(channels(&mut tx, sana, by_id(id)).await.unwrap().len(), 1);
}

#[tokio::test]
async fn history_pages_backwards_and_reading_only_moves_forward() {
    let mut tx = tx().await;
    let aman = Uuid::new_v4();
    let id = room(&mut tx, aman).await;
    say(&mut tx, id, "one").await;
    let two = say(&mut tx, id, "two").await;
    say(&mut tx, id, "three").await;
    sqlx::query("update messages set deleted_at = now() where id = $1")
        .bind(two)
        .execute(&mut *tx)
        .await
        .unwrap();

    let (page, more) = messages(&mut tx, id, 0, 2).await.unwrap();
    let bodies: Vec<&str> = page.iter().map(|m| m.body_md.as_str()).collect();
    assert_eq!((bodies, more), (vec!["", "three"], true));
    assert!(page[0].deleted);
    let (page, more) = messages(&mut tx, id, page[0].seq, 2).await.unwrap();
    assert_eq!((page.len(), page[0].seq, more), (1, 1, false));

    for (seq, unread) in [(2, 1), (1, 1), (99, 0)] {
        assert!(mark_read(&mut tx, aman, id, seq).await.unwrap());
        let row = &channels(&mut tx, aman, by_id(id)).await.unwrap()[0];
        assert_eq!(row.unread, unread);
    }
    say(&mut tx, id, "four").await;
    let row = &channels(&mut tx, aman, by_id(id)).await.unwrap()[0];
    assert_eq!(row.unread, 1); // reading "up to 99" did not skip ahead
}

#[tokio::test]
async fn a_pair_has_one_dm_that_nobody_else_can_join() {
    let mut tx = tx().await;
    let (aman, riya, admin) = (Uuid::new_v4(), Uuid::new_v4(), Uuid::new_v4());

    let first = open_dm(&mut tx, aman, riya).await.unwrap();
    assert_eq!(open_dm(&mut tx, riya, aman).await.unwrap(), first);
    let row = &channels(&mut tx, aman, by_id(first)).await.unwrap()[0];
    assert_eq!(row.dm_peer, Some(riya));

    join(&mut tx, admin, first).await.unwrap();
    assert!(
        channels(&mut tx, admin, by_id(first))
            .await
            .unwrap()
            .is_empty()
    );
}

#[tokio::test]
async fn cached_names_still_show_when_identity_is_down() {
    let mut tx = tx().await;
    let (known, unknown) = (Uuid::new_v4(), Uuid::new_v4());
    let aman = MemberSummary {
        display_name: "Aman".into(),
        active: true,
        kind: MemberKind::Human as i32,
        version: 1,
        ..Default::default()
    };
    store::save_member(&mut tx, known, &aman).await.unwrap();

    let identity = Identity::new("127.0.0.1:1").unwrap();
    let found = identity
        .resolve(&mut tx, &[known, unknown], "token", "test")
        .await
        .unwrap();
    assert_eq!(found[&known].display_name, "Aman");
    assert!(!found.contains_key(&unknown));
}
