//! These need chat-db. Each test works in a transaction that is never committed.

use sqlx::{Connection, PgConnection, Postgres, Transaction};

use super::*;
use crate::contracts::events as ev;
use crate::contracts::identity::{MemberKind, MemberSummary};

async fn tx() -> Transaction<'static, Postgres> {
    let url = crate::config::Config::load().db_url;
    let pool = PgPool::connect(&url).await.expect("is chat-db running?");
    sqlx::migrate!().run(&pool).await.expect("migrate");
    pool.begin().await.expect("begin")
}

async fn send(db: &mut PgConnection, payload: Payload) {
    let event = EventEnvelope {
        event_id: Uuid::new_v4().to_string(),
        payload: Some(payload),
        ..Default::default()
    };
    apply(db, &event).await.expect("apply");
}

fn added(project: Uuid, member: Uuid) -> Payload {
    Payload::ProjectMemberAdded(ev::ProjectMemberAdded {
        project_id: project.to_string(),
        member_id: member.to_string(),
        role: "developer".into(),
    })
}

fn removed(project: Uuid, member: Uuid) -> Payload {
    Payload::ProjectMemberRemoved(ev::ProjectMemberRemoved {
        project_id: project.to_string(),
        member_id: member.to_string(),
        role: "developer".into(),
    })
}

fn task(project: Uuid, task: Uuid) -> Payload {
    Payload::TaskCreated(ev::TaskCreated {
        project_id: project.to_string(),
        task_id: task.to_string(),
        key: "CHK-1".into(),
        title: "Draw the map".into(),
        ..Default::default()
    })
}

fn summary(id: Uuid, name: &str, active: bool, version: i64) -> MemberSummary {
    MemberSummary {
        id: id.to_string(),
        display_name: name.into(),
        active,
        kind: MemberKind::Human as i32,
        version,
        ..Default::default()
    }
}

/// How many of the project's channels the member can currently use.
async fn open_channels(db: &mut PgConnection, project: Uuid, member: Uuid) -> i64 {
    sqlx::query_scalar(
        "select count(*) from channel_members m join channels c on c.id = m.channel_id
         where c.project_id = $1 and m.member_id = $2 and m.left_at is null",
    )
    .bind(project)
    .bind(member)
    .fetch_one(db)
    .await
    .unwrap()
}

#[tokio::test]
async fn membership_covers_the_room_and_every_thread() {
    let mut tx = tx().await;
    let (project, early, late) = (Uuid::new_v4(), Uuid::new_v4(), Uuid::new_v4());

    send(&mut tx, added(project, early)).await;
    send(&mut tx, task(project, Uuid::new_v4())).await;
    send(&mut tx, added(project, late)).await;
    assert_eq!(open_channels(&mut tx, project, early).await, 2);
    assert_eq!(open_channels(&mut tx, project, late).await, 2);

    send(&mut tx, removed(project, early)).await;
    assert_eq!(open_channels(&mut tx, project, early).await, 0);
    assert_eq!(open_channels(&mut tx, project, late).await, 2);

    // A thread made while someone is away does not include them until they return.
    send(&mut tx, task(project, Uuid::new_v4())).await;
    assert_eq!(open_channels(&mut tx, project, early).await, 0);
    send(&mut tx, added(project, early)).await;
    assert_eq!(open_channels(&mut tx, project, early).await, 3);
}

#[tokio::test]
async fn names_and_archiving_follow_the_project_and_task() {
    let mut tx = tx().await;
    let (project, task_id) = (Uuid::new_v4(), Uuid::new_v4());

    send(&mut tx, task(project, task_id)).await; // before project.created
    send(
        &mut tx,
        Payload::ProjectCreated(ev::ProjectCreated {
            project_id: project.to_string(),
            key: "CHK".into(),
            name: "Checkout".into(),
        }),
    )
    .await;
    send(
        &mut tx,
        Payload::TaskRenamed(ev::TaskRenamed {
            task_id: task_id.to_string(),
            key: "CHK-1".into(),
            title: "Draw the campus map".into(),
        }),
    )
    .await;
    send(
        &mut tx,
        Payload::ProjectUpdated(ev::ProjectUpdated {
            project_id: project.to_string(),
            key: "CHK".into(),
            name: "Checkout 2".into(),
            status: "archived".into(),
        }),
    )
    .await;

    let rows: Vec<(String, bool)> = sqlx::query_as(
        "select name, archived_at is not null from channels where project_id = $1 order by kind",
    )
    .bind(project)
    .fetch_all(&mut *tx)
    .await
    .unwrap();
    assert_eq!(
        rows,
        vec![
            ("Checkout 2".to_string(), true),
            ("CHK-1 Draw the campus map".to_string(), true)
        ]
    );
}

#[tokio::test]
async fn deactivation_closes_access_and_old_versions_change_nothing() {
    let mut tx = tx().await;
    let (project, who) = (Uuid::new_v4(), Uuid::new_v4());
    let created = |m| Payload::MemberCreated(ev::MemberCreated { member: Some(m) });
    let updated = |m| Payload::MemberUpdated(ev::MemberUpdated { member: Some(m) });

    send(&mut tx, created(summary(who, "Aman", true, 1))).await;
    send(&mut tx, added(project, who)).await;
    let off = Payload::MemberDeactivated(ev::MemberDeactivated {
        member: Some(summary(who, "Aman", false, 3)),
    });
    send(&mut tx, off).await;
    assert_eq!(open_channels(&mut tx, project, who).await, 0);

    send(&mut tx, updated(summary(who, "Stale", true, 2))).await;
    send(&mut tx, added(project, who)).await;
    assert_eq!(open_channels(&mut tx, project, who).await, 0);
    let name: String =
        sqlx::query_scalar("select display_name from member_cache where member_id = $1")
            .bind(who)
            .fetch_one(&mut *tx)
            .await
            .unwrap();
    assert_eq!(name, "Aman");
}

#[tokio::test]
async fn a_repeated_event_is_skipped_and_a_bad_one_is_permanent() {
    let mut tx = tx().await;
    let (project, who) = (Uuid::new_v4(), Uuid::new_v4());
    let event = EventEnvelope {
        event_id: Uuid::new_v4().to_string(),
        payload: Some(added(project, who)),
        ..Default::default()
    };
    apply(&mut tx, &event).await.unwrap();
    send(&mut tx, removed(project, who)).await;
    apply(&mut tx, &event).await.unwrap(); // redelivery must not undo the removal
    assert_eq!(open_channels(&mut tx, project, who).await, 0);

    let bad = EventEnvelope {
        event_id: Uuid::new_v4().to_string(),
        payload: Some(Payload::ProjectCreated(ev::ProjectCreated {
            project_id: "nonsense".into(),
            ..Default::default()
        })),
        ..Default::default()
    };
    let mut nested = tx.begin().await.unwrap();
    assert!(matches!(
        apply(&mut nested, &bad).await,
        Err(Error::Permanent(_))
    ));
}
