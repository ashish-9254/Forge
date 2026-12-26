//! Applies one event to Chat's data. Recording the event id and making the change happen
//! in one transaction, so a repeat is skipped and a failure leaves no trace.

use prost::Message;
use sqlx::{PgConnection, PgPool};
use uuid::Uuid;

use crate::contracts::events::{EventEnvelope, event_envelope::Payload};
use crate::store;

#[derive(Debug)]
pub enum Error {
    /// The event can never be processed. It is dropped.
    Permanent(String),
    /// The database failed. The event is tried again.
    Database(sqlx::Error),
}

impl From<sqlx::Error> for Error {
    fn from(e: sqlx::Error) -> Self {
        Error::Database(e)
    }
}

pub async fn handle(pool: &PgPool, body: &[u8]) -> Result<(), Error> {
    let event = EventEnvelope::decode(body)
        .map_err(|e| Error::Permanent(format!("not an EventEnvelope: {e}")))?;
    let mut tx = pool.begin().await?;
    apply(&mut tx, &event).await?;
    tx.commit().await?;
    Ok(())
}

pub async fn apply(db: &mut PgConnection, event: &EventEnvelope) -> Result<(), Error> {
    let Some(payload) = &event.payload else {
        return Ok(()); // a kind this build does not know
    };
    if event.event_id.is_empty() {
        return Err(Error::Permanent(format!(
            "{} has no event_id",
            event.r#type
        )));
    }
    if !store::mark_processed(db, &event.event_id).await? {
        return Ok(());
    }

    match payload {
        Payload::MemberCreated(e) => member(db, e.member.as_ref()).await?,
        Payload::MemberUpdated(e) => member(db, e.member.as_ref()).await?,
        Payload::MemberDeactivated(e) => member(db, e.member.as_ref()).await?,
        Payload::ProjectCreated(e) => {
            store::name_room(db, id(&e.project_id)?, &e.name).await?;
        }
        Payload::ProjectUpdated(e) => {
            let project = id(&e.project_id)?;
            store::name_room(db, project, &e.name).await?;
            store::set_archived(db, project, e.status == "archived").await?;
        }
        Payload::ProjectMemberAdded(e) => {
            store::join_project(db, id(&e.project_id)?, id(&e.member_id)?).await?;
        }
        Payload::ProjectMemberRemoved(e) => {
            store::leave_project(db, id(&e.project_id)?, id(&e.member_id)?).await?;
        }
        Payload::TaskCreated(e) => {
            store::create_thread(db, id(&e.project_id)?, id(&e.task_id)?, &e.key, &e.title).await?;
        }
        Payload::TaskRenamed(e) => {
            store::rename_thread(db, id(&e.task_id)?, &e.key, &e.title).await?;
        }
        _ => {} // not bound to chat.q yet
    }
    Ok(())
}

async fn member(
    db: &mut PgConnection,
    member: Option<&crate::contracts::identity::MemberSummary>,
) -> Result<(), Error> {
    let m = member.ok_or_else(|| Error::Permanent("member event without a member".into()))?;
    store::save_member(db, id(&m.id)?, m).await?;
    Ok(())
}

fn id(text: &str) -> Result<Uuid, Error> {
    Uuid::parse_str(text).map_err(|_| Error::Permanent(format!("{text:?} is not a UUID")))
}

#[cfg(test)]
mod tests;
