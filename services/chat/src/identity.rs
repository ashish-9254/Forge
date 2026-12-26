//! Calls to Identity, and member names: from Chat's cache first, then from Identity.

use std::collections::HashMap;
use std::time::Duration;

use sqlx::PgConnection;
use tonic::metadata::MetadataValue;
use tonic::transport::{Channel, Endpoint};
use tonic::{Request, Status};
use uuid::Uuid;

use crate::contracts::identity::identity_service_client::IdentityServiceClient;
use crate::contracts::identity::{GetMemberSummariesRequest, MemberSummary, SigningKey};
use crate::{queries, store};

#[derive(Clone)]
pub struct Identity {
    client: IdentityServiceClient<Channel>,
}

impl Identity {
    /// Does not connect yet, so Chat starts even when Identity is down.
    pub fn new(addr: &str) -> Result<Self, tonic::transport::Error> {
        let channel = Endpoint::from_shared(format!("http://{addr}"))?
            .connect_timeout(Duration::from_secs(2))
            .timeout(Duration::from_secs(3))
            .connect_lazy();
        Ok(Self {
            client: IdentityServiceClient::new(channel),
        })
    }

    pub async fn signing_keys(&self) -> Result<Vec<SigningKey>, Status> {
        let reply = self.client.clone().get_signing_keys(()).await?;
        Ok(reply.into_inner().keys)
    }

    /// Asks with the caller's own token and correlation id.
    async fn summaries(
        &self,
        ids: &[Uuid],
        token: &str,
        correlation_id: &str,
    ) -> Result<Vec<MemberSummary>, Status> {
        let mut request = Request::new(GetMemberSummariesRequest {
            ids: ids.iter().map(Uuid::to_string).collect(),
        });
        let headers = [
            ("authorization", format!("Bearer {token}")),
            ("x-correlation-id", correlation_id.to_string()),
        ];
        for (name, value) in headers {
            if let Ok(value) = MetadataValue::try_from(value) {
                request.metadata_mut().insert(name, value);
            }
        }
        let reply = self.client.clone().get_member_summaries(request).await?;
        Ok(reply.into_inner().members)
    }

    /// Returns the members it can find. If Identity cannot be reached it still returns
    /// what the cache had. Only a database failure is an error.
    pub async fn resolve(
        &self,
        db: &mut PgConnection,
        ids: &[Uuid],
        token: &str,
        correlation_id: &str,
    ) -> sqlx::Result<HashMap<Uuid, MemberSummary>> {
        let mut found = queries::members(db, ids).await?;
        let mut missing: Vec<Uuid> = ids
            .iter()
            .copied()
            .filter(|id| !found.contains_key(id))
            .collect();
        missing.sort();
        missing.dedup();
        for chunk in missing.chunks(200) {
            match self.summaries(chunk, token, correlation_id).await {
                Ok(members) => {
                    for m in members {
                        if let Ok(id) = Uuid::parse_str(&m.id) {
                            store::save_member(db, id, &m).await?;
                            found.insert(id, m);
                        }
                    }
                }
                Err(e) => {
                    tracing::warn!(correlation_id, error = %e, "identity lookup failed; showing cached members only");
                    break;
                }
            }
        }
        Ok(found)
    }
}
