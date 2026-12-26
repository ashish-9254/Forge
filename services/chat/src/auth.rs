//! Verifies access tokens locally with Identity's public keys, so Chat keeps working while
//! Identity is stopped.

use std::collections::HashMap;
use std::sync::RwLock;
use std::time::{Duration, Instant};

use jsonwebtoken::{Algorithm, DecodingKey, Validation, decode, decode_header};
use serde::{Deserialize, Serialize};
use tokio::sync::Mutex;
use tonic::Status;
use uuid::Uuid;

use crate::identity::Identity;

/// An unknown key id causes at most one call to Identity in this time.
const REFRESH_GAP: Duration = Duration::from_secs(10);

/// Who is making a request, taken from a verified token.
#[derive(Debug)]
pub struct Caller {
    pub member_id: Uuid,
    pub roles: Vec<String>,
    /// True for a token exchanged for a personal access token.
    pub scoped: bool,
}

impl Caller {
    pub fn is_admin(&self) -> bool {
        self.roles.iter().any(|r| r == "admin")
    }

    /// Chat has no token scopes of its own, so a scoped token may not read or manage chat.
    pub fn require_login(&self) -> Result<(), Status> {
        if self.scoped {
            return Err(Status::permission_denied("this needs a normal login"));
        }
        Ok(())
    }
}

#[derive(Deserialize)]
struct Claims {
    sub: String,
    #[serde(default)]
    roles: Vec<String>,
    scopes: Option<Vec<String>>,
}

#[derive(Serialize, Deserialize)]
struct Saved {
    kid: String,
    public_key: String,
}

pub struct Keys {
    identity: Identity,
    file: String,
    keys: RwLock<HashMap<String, DecodingKey>>,
    /// When Identity was last asked, and whether it answered.
    last: Mutex<Option<(Instant, bool)>>,
}

impl Keys {
    pub fn new(identity: Identity, file: String) -> Self {
        Self {
            identity,
            file,
            keys: RwLock::default(),
            last: Mutex::default(),
        }
    }

    /// Fills the key set at startup: from Identity, otherwise from the saved copy.
    pub async fn load(&self) {
        if self.refresh().await {
            tracing::info!("signing keys loaded from Identity");
            return;
        }
        let saved = std::fs::read(&self.file)
            .ok()
            .and_then(|data| serde_json::from_slice::<Vec<Saved>>(&data).ok());
        match saved {
            Some(saved) if self.set(&saved) => {
                tracing::info!(file = %self.file, "signing keys loaded from the saved copy");
            }
            _ => tracing::warn!("no signing keys yet; waiting for Identity"),
        }
    }

    /// Asks Identity unless it was asked a moment ago. True if it answered.
    async fn refresh(&self) -> bool {
        let mut last = self.last.lock().await;
        if let Some((at, answered)) = *last
            && at.elapsed() < REFRESH_GAP
        {
            return answered;
        }
        let answered = match self.identity.signing_keys().await {
            Ok(list) => {
                let saved: Vec<Saved> = list
                    .into_iter()
                    .map(|k| Saved {
                        kid: k.kid,
                        public_key: k.public_key,
                    })
                    .collect();
                if self.set(&saved) {
                    self.save(&saved);
                }
                true
            }
            Err(e) => {
                tracing::warn!(error = %e, "could not fetch signing keys");
                false
            }
        };
        *last = Some((Instant::now(), answered));
        answered
    }

    fn set(&self, saved: &[Saved]) -> bool {
        let keys: HashMap<_, _> = saved
            .iter()
            .filter_map(|s| {
                let key = DecodingKey::from_rsa_pem(s.public_key.as_bytes()).ok()?;
                Some((s.kid.clone(), key))
            })
            .collect();
        if keys.is_empty() {
            return false;
        }
        *self.keys.write().expect("key lock") = keys;
        true
    }

    /// Writes through a temporary file, so a crash cannot leave half a file.
    fn save(&self, saved: &[Saved]) {
        let tmp = format!("{}.tmp", self.file);
        let result = serde_json::to_vec_pretty(saved)
            .map_err(std::io::Error::from)
            .and_then(|data| std::fs::write(&tmp, data))
            .and_then(|()| std::fs::rename(&tmp, &self.file));
        if let Err(e) = result {
            tracing::warn!(file = %self.file, error = %e, "could not save the signing keys");
        }
    }

    fn get(&self, kid: &str) -> Option<DecodingKey> {
        self.keys.read().expect("key lock").get(kid).cloned()
    }

    /// Unavailable means "cannot tell right now"; Unauthenticated means the token is bad.
    pub async fn verify(&self, token: &str) -> Result<Caller, Status> {
        let bad = || Status::unauthenticated("invalid or expired token");
        let kid = decode_header(token)
            .ok()
            .and_then(|h| h.kid)
            .ok_or_else(bad)?;
        let key = match self.get(&kid) {
            Some(key) => key,
            None => {
                let answered = self.refresh().await;
                match self.get(&kid) {
                    Some(key) => key,
                    None if answered => return Err(bad()),
                    None => return Err(Status::unavailable("cannot verify tokens right now")),
                }
            }
        };
        let mut rules = Validation::new(Algorithm::RS256);
        rules.set_issuer(&["forge-identity"]);
        rules.set_required_spec_claims(&["exp", "iss", "sub"]);
        rules.leeway = 0;
        let claims = decode::<Claims>(token, &key, &rules)
            .map_err(|_| bad())?
            .claims;
        Ok(Caller {
            member_id: Uuid::parse_str(&claims.sub).map_err(|_| bad())?,
            roles: claims.roles,
            scoped: claims.scopes.is_some(),
        })
    }
}

#[cfg(test)]
mod tests {
    use std::time::{SystemTime, UNIX_EPOCH};

    use jsonwebtoken::{EncodingKey, Header, encode};
    use rsa::pkcs8::{EncodePrivateKey, EncodePublicKey, LineEnding};
    use rsa::{Generate, PrivateKey};
    use serde_json::{Value, json};
    use tonic::Code;

    use super::*;

    /// A throw-away key pair: (private PEM, public PEM).
    fn pair() -> (String, String) {
        let private = PrivateKey::generate();
        (
            private.to_pkcs8_pem(LineEnding::LF).unwrap().to_string(),
            private
                .to_public_key()
                .to_public_key_pem(LineEnding::LF)
                .unwrap(),
        )
    }

    fn sign(private: &str, kid: &str, claims: Value) -> String {
        let mut header = Header::new(Algorithm::RS256);
        header.kid = Some(kid.into());
        let key = EncodingKey::from_rsa_pem(private.as_bytes()).unwrap();
        encode(&header, &claims, &key).unwrap()
    }

    fn claims(issuer: &str, expires_in: i64) -> Value {
        let now = SystemTime::now().duration_since(UNIX_EPOCH).unwrap();
        json!({
            "sub": Uuid::new_v4().to_string(),
            "roles": ["admin"],
            "iss": issuer,
            "exp": now.as_secs() as i64 + expires_in,
        })
    }

    /// Keys for an Identity that is not running.
    fn offline(file: &std::path::Path) -> Keys {
        let identity = Identity::new("127.0.0.1:1").unwrap();
        Keys::new(identity, file.to_string_lossy().into_owned())
    }

    #[tokio::test]
    async fn tokens_are_checked_with_saved_keys_while_identity_is_down() {
        let (private, public) = pair();
        let (stranger, _) = pair();
        let file = std::env::temp_dir().join(format!("chat-keys-{}.json", Uuid::new_v4()));
        let saved = vec![Saved {
            kid: "k1".into(),
            public_key: public,
        }];
        std::fs::write(&file, serde_json::to_vec(&saved).unwrap()).unwrap();
        let keys = offline(&file);
        keys.load().await;
        std::fs::remove_file(&file).unwrap();

        let good = sign(&private, "k1", claims("forge-identity", 60));
        let caller = keys.verify(&good).await.unwrap();
        assert!(caller.is_admin() && caller.require_login().is_ok());

        let mut limited = claims("forge-identity", 60);
        limited["scopes"] = json!(["tasks:read"]);
        let caller = keys.verify(&sign(&private, "k1", limited)).await.unwrap();
        assert_eq!(
            caller.require_login().unwrap_err().code(),
            Code::PermissionDenied
        );

        for token in [
            sign(&private, "k1", claims("forge-identity", -5)),
            sign(&private, "k1", claims("someone-else", 60)),
            sign(&stranger, "k1", claims("forge-identity", 60)),
            "not a token".to_string(),
        ] {
            let code = keys.verify(&token).await.unwrap_err().code();
            assert_eq!(code, Code::Unauthenticated);
        }

        let unknown = sign(&private, "k2", claims("forge-identity", 60));
        let code = keys.verify(&unknown).await.unwrap_err().code();
        assert_eq!(code, Code::Unavailable);
    }
}
