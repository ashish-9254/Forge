//! Task keys such as CHK-142 in message text. A key is looked up with the author's own
//! token, when their message is pushed or when they next read it.

use std::collections::HashMap;

use sqlx::PgConnection;
use tonic::{Code, Status};
use uuid::Uuid;

use super::{Api, Session, internal};
use crate::contracts::chat::TaskLink;
use crate::queries::{self, MessageRow, extras};

/// The most keys read from one message, and the most looked up for one request.
const LIMIT: usize = 10;

/// The task keys in a text, in order and without repeats.
fn keys(body: &str) -> Vec<String> {
    let mut found: Vec<String> = Vec::new();
    let words = body.split(|c: char| !c.is_ascii_alphanumeric() && c != '-');
    for word in words.map(|w| w.trim_matches('-')) {
        let Some((project, number)) = word.split_once('-') else {
            continue;
        };
        let is_key = (2..=10).contains(&project.len())
            && project.starts_with(|c: char| c.is_ascii_uppercase())
            && project
                .bytes()
                .all(|b| b.is_ascii_uppercase() || b.is_ascii_digit())
            && (1..=9).contains(&number.len())
            && !number.starts_with('0')
            && number.bytes().all(|b| b.is_ascii_digit());
        if is_key && found.len() < LIMIT && !found.iter().any(|k| k == word) {
            found.push(word.to_string());
        }
    }
    found
}

impl Api {
    /// The links of each message a person wrote. A key that cannot be resolved is still
    /// listed, with no task id, and shows as plain text.
    pub(super) async fn task_links(
        &self,
        db: &mut PgConnection,
        session: &Session,
        rows: &[MessageRow],
    ) -> Result<HashMap<Uuid, Vec<TaskLink>>, Status> {
        let ids: Vec<Uuid> = rows.iter().map(|r| r.id).collect();
        let known: HashMap<(Uuid, String), Uuid> = queries::task_links(db, &ids)
            .await
            .map_err(internal)?
            .into_iter()
            .filter_map(|(message, key, task)| task.map(|task| ((message, key), task)))
            .collect();

        let mut links = HashMap::new();
        let mut lookups = LIMIT;
        // System messages have no author, and deleted messages have no text.
        for row in rows.iter().filter(|r| r.author_id.is_some() && !r.deleted) {
            let mut mine = Vec::new();
            for key in keys(&row.body_md) {
                let mut task = known.get(&(row.id, key.clone())).copied();
                let own = row.author_id == Some(session.who.member_id);
                if task.is_none() && own && lookups > 0 {
                    lookups -= 1;
                    let found = self
                        .tracker
                        .resolve(&key, &session.token, &session.correlation_id)
                        .await;
                    match found {
                        Ok(id) => {
                            extras::save_link(db, row.id, &key, id)
                                .await
                                .map_err(internal)?;
                            task = Some(id);
                        }
                        Err(e) if matches!(e.code(), Code::NotFound | Code::PermissionDenied) => {}
                        Err(e) => {
                            tracing::warn!(correlation_id = %session.correlation_id, error = %e, "cannot resolve task keys");
                            lookups = 0;
                        }
                    }
                }
                mine.push(TaskLink {
                    key,
                    task_id: task.map(|id| id.to_string()).unwrap_or_default(),
                });
            }
            links.insert(row.id, mine);
        }
        Ok(links)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn keys_are_found_in_ordinary_writing() {
        let text = "See CHK-142, (NB-7) and CHK-142 again. Not chk-1, A-1, CHK-0 or CHK-1x.";
        assert_eq!(keys(text), vec!["CHK-142", "NB-7"]);
        assert!(keys("no keys here - none").is_empty());
        let many: String = (1..30).map(|n| format!("CHK-{n} ")).collect();
        assert_eq!(keys(&many).len(), LIMIT);
    }
}
