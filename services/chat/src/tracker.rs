//! Calls to Tracker, always with the token of the person Chat is acting for, so Tracker
//! applies that person's permissions.

use std::time::Duration;

use tonic::metadata::MetadataValue;
use tonic::transport::{Channel, Endpoint};
use tonic::{Request, Status};
use uuid::Uuid;

use crate::contracts::tracker::ResolveTaskKeyRequest;
use crate::contracts::tracker::tracker_service_client::TrackerServiceClient;

#[derive(Clone)]
pub struct Tracker {
    client: TrackerServiceClient<Channel>,
}

impl Tracker {
    /// Does not connect yet, so Chat starts even when Tracker is down.
    pub fn new(addr: &str) -> Result<Self, tonic::transport::Error> {
        let channel = Endpoint::from_shared(format!("http://{addr}"))?
            .connect_timeout(Duration::from_secs(1))
            .timeout(Duration::from_secs(2))
            .connect_lazy();
        Ok(Self {
            client: TrackerServiceClient::new(channel),
        })
    }

    /// The id of the task behind a key such as CHK-142.
    pub async fn resolve(
        &self,
        key: &str,
        token: &str,
        correlation_id: &str,
    ) -> Result<Uuid, Status> {
        let mut request = Request::new(ResolveTaskKeyRequest {
            key: key.to_string(),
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
        let task = self.client.clone().resolve_task_key(request).await?;
        Uuid::parse_str(&task.into_inner().id)
            .map_err(|_| Status::internal("Tracker sent an id that is not a UUID"))
    }
}
