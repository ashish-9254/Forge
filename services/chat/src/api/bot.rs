//! PostBotMessage, how an agent such as Standup writes into a project room. Bot tokens are
//! scoped, so this is the one call that does not ask for a normal login.

use serde::Deserialize;
use tonic::{Request, Response, Status};

use super::{Api, internal};
use crate::contracts::chat::server_frame::Frame;
use crate::contracts::chat::{Message, PostBotMessageRequest, UnreadChanged};
use crate::contracts::identity::MemberKind;
use crate::queries::{extras, writes};

impl Api {
    pub(super) async fn bot_post(
        &self,
        request: Request<PostBotMessageRequest>,
    ) -> Result<Response<Message>, Status> {
        let session = self.authenticate(&request).await?;
        if !has_scope(&session.token, "tasks:write") {
            return Err(Status::permission_denied(
                "posting needs a bot token with tasks:write",
            ));
        }
        let me = session.who.member_id;
        let mut db = self.db().await?;
        let people = self
            .identity
            .resolve(&mut db, &[me], &session.token, &session.correlation_id)
            .await
            .map_err(internal)?;
        let is_bot = people
            .get(&me)
            .is_some_and(|m| m.active && m.kind() == MemberKind::Bot);
        if !is_bot {
            return Err(Status::permission_denied("only bots can post this way"));
        }

        let req = request.into_inner();
        let body = req.body_md.trim();
        if body.is_empty() || body.chars().count() > 4000 || body.contains('\0') {
            return Err(Status::invalid_argument(
                "a message must be 1 to 4000 characters",
            ));
        }
        let (channel, archived) = extras::room(&mut db, &req.project)
            .await
            .map_err(internal)?
            .ok_or_else(|| Status::not_found("no such project room"))?;
        if archived {
            return Err(Status::failed_precondition("this channel is archived"));
        }
        let id = extras::post(&mut db, channel, me, body)
            .await
            .map_err(internal)?;

        let row = writes::message(&mut db, id).await.map_err(internal)?;
        let message = self
            .messages(&mut db, &session, vec![row])
            .await?
            .pop()
            .ok_or_else(|| Status::internal("something went wrong"))?;
        let audience = writes::audience(&mut db, channel).await.map_err(internal)?;
        for (member, unread_count, total_unread) in audience {
            self.hub
                .send(member, Frame::MessageCreated(message.clone()));
            let changed = UnreadChanged {
                channel_id: channel.to_string(),
                unread_count,
                total_unread,
            };
            self.hub.send(member, Frame::Unread(changed));
        }
        Ok(Response::new(message))
    }
}

/// Whether an already verified token carries a scope. Call it only after `authenticate`.
fn has_scope(token: &str, wanted: &str) -> bool {
    #[derive(Deserialize)]
    struct Claims {
        #[serde(default)]
        scopes: Vec<String>,
    }
    jsonwebtoken::dangerous::insecure_decode::<Claims>(token)
        .is_ok_and(|t| t.claims.scopes.iter().any(|s| s == wanted))
}

#[cfg(test)]
mod tests {
    use jsonwebtoken::{EncodingKey, Header, encode};
    use serde_json::json;

    use super::*;

    #[test]
    fn a_read_only_token_may_not_post() {
        let token = |claims| {
            let key = EncodingKey::from_secret(b"only for this test").unwrap();
            encode(&Header::default(), &claims, &key).unwrap()
        };
        let read = token(json!({"scopes": ["tasks:read"]}));
        let write = token(json!({"scopes": ["tasks:read", "tasks:write"]}));
        assert!(!has_scope(&read, "tasks:write"));
        assert!(!has_scope(&token(json!({})), "tasks:write"));
        assert!(has_scope(&write, "tasks:write"));
    }
}
