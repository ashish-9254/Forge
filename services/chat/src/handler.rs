//! Applies one event to Chat's data. Recording the event id and making the change happen
//! in one transaction, so a repeat is skipped and a failure leaves no trace. The result
//! says what open connections should be told once that transaction has committed.

use prost::Message;
use sqlx::{PgConnection, PgPool};
use uuid::Uuid;

use crate::contracts::events::{EventEnvelope, event_envelope::Payload};
use crate::contracts::identity::Role;
use crate::queries::admin;
use crate::queries::events as notes;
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

#[derive(Debug, PartialEq)]
pub enum Notice {
    /// A channel changed. With no member, everyone in it is told.
    Channel { channel: Uuid, member: Option<Uuid> },
    /// Someone can no longer see a channel.
    Lost { channel: Uuid, member: Uuid },
    /// A system message was posted.
    Message { channel: Uuid, message: Uuid },
}

pub async fn handle(pool: &PgPool, body: &[u8]) -> Result<Vec<Notice>, Error> {
    let event = EventEnvelope::decode(body)
        .map_err(|e| Error::Permanent(format!("not an EventEnvelope: {e}")))?;
    let mut tx = pool.begin().await?;
    let notices = apply(&mut tx, &event).await?;
    tx.commit().await?;
    Ok(notices)
}

pub async fn apply(db: &mut PgConnection, event: &EventEnvelope) -> Result<Vec<Notice>, Error> {
    let nothing = Ok(Vec::new());
    let Some(payload) = &event.payload else {
        return nothing; // a kind this build does not know
    };
    if event.event_id.is_empty() {
        return Err(Error::Permanent(format!(
            "{} has no event_id",
            event.r#type
        )));
    }
    if !store::mark_processed(db, &event.event_id).await? {
        return nothing;
    }

    match payload {
        Payload::MemberCreated(e) => member(db, e.member.as_ref()).await?,
        Payload::MemberUpdated(e) => member(db, e.member.as_ref()).await?,
        Payload::MemberDeactivated(e) => member(db, e.member.as_ref()).await?,
        Payload::MemberRolesChanged(e) => {
            let who = id(&e.member_id)?;
            let is_admin = e.roles.contains(&(Role::Admin as i32));
            let closed = admin::set_standing(db, who, is_admin, e.version).await?;
            return Ok(closed
                .into_iter()
                .map(|channel| Notice::Lost {
                    channel,
                    member: who,
                })
                .collect());
        }
        Payload::ProjectCreated(e) => {
            let project = id(&e.project_id)?;
            store::name_room(db, project, &e.name).await?;
            return Ok(changed(notes::project_channels(db, project).await?, None));
        }
        Payload::ProjectUpdated(e) => {
            let project = id(&e.project_id)?;
            store::name_room(db, project, &e.name).await?;
            store::set_archived(db, project, e.status == "archived").await?;
            return Ok(changed(notes::project_channels(db, project).await?, None));
        }
        Payload::ProjectMemberAdded(e) => {
            let (project, who) = (id(&e.project_id)?, id(&e.member_id)?);
            store::join_project(db, project, who).await?;
            let channels = notes::member_channels(db, project, who).await?;
            return Ok(changed(channels, Some(who)));
        }
        Payload::ProjectMemberRemoved(e) => {
            let (project, who) = (id(&e.project_id)?, id(&e.member_id)?);
            // Read the list first: afterwards there is nothing left to list.
            let channels = notes::member_channels(db, project, who).await?;
            store::leave_project(db, project, who).await?;
            return Ok(channels
                .into_iter()
                .map(|channel| Notice::Lost {
                    channel,
                    member: who,
                })
                .collect());
        }
        Payload::TaskCreated(e) => {
            let task = id(&e.task_id)?;
            store::create_thread(db, id(&e.project_id)?, task, &e.key, &e.title).await?;
            let thread = notes::thread(db, task).await?;
            return Ok(changed(thread.into_iter().collect(), None));
        }
        Payload::TaskRenamed(e) => {
            let task = id(&e.task_id)?;
            store::rename_thread(db, task, &e.key, &e.title).await?;
            let thread = notes::thread(db, task).await?;
            return Ok(changed(thread.into_iter().collect(), None));
        }
        // System messages come only from public events: a thread is read by Developers.
        Payload::TaskHandedOff(e) => {
            let (from, to) = (id(&e.from_member_id)?, id(&e.to_member_id)?);
            let text = format!(
                "{} handed {} to {}",
                notes::name(db, from).await?,
                e.key,
                notes::name(db, to).await?
            );
            return post(db, id(&e.task_id)?, from, &text).await;
        }
        Payload::TaskStateChanged(e) => {
            let actor = id(&e.actor_id)?;
            let text = format!(
                "{} moved {} from {} to {}",
                notes::name(db, actor).await?,
                e.key,
                e.from_state.replace('_', " "),
                e.to_state.replace('_', " ")
            );
            return post(db, id(&e.task_id)?, actor, &text).await;
        }
        Payload::TaskSubmittedForReview(e) => {
            let actor = id(&e.actor_id)?;
            let text = format!(
                "{} submitted {} for review (PR #{})",
                notes::name(db, actor).await?,
                e.key,
                e.pr_number
            );
            return post(db, id(&e.task_id)?, actor, &text).await;
        }
        Payload::TaskApproved(e) => {
            let approver = id(&e.approver_id)?;
            let own = if e.self_approved {
                " (self-approved)"
            } else {
                ""
            };
            let text = format!(
                "{} approved {}{own}",
                notes::name(db, approver).await?,
                e.key
            );
            return post(db, id(&e.task_id)?, approver, &text).await;
        }
    }
    nothing
}

fn changed(channels: Vec<Uuid>, member: Option<Uuid>) -> Vec<Notice> {
    channels
        .into_iter()
        .map(|channel| Notice::Channel { channel, member })
        .collect()
}

/// Posts into the task's thread. A task with no thread here gets no message.
async fn post(
    db: &mut PgConnection,
    task: Uuid,
    actor: Uuid,
    text: &str,
) -> Result<Vec<Notice>, Error> {
    let posted = notes::system_message(db, task, actor, text).await?;
    Ok(posted
        .map(|(channel, message)| Notice::Message { channel, message })
        .into_iter()
        .collect())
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
