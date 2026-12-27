//! Everything read from environment variables. The defaults are for local development only.

pub struct Config {
    pub db_url: String,
    pub rabbit_url: String,
    pub identity_addr: String,
    pub tracker_addr: String,
    pub grpc_port: String,
    pub ws_port: String,
    pub keys_file: String,
}

impl Config {
    pub fn load() -> Self {
        Self {
            db_url: var("DB_URL", "postgres://forge:forge@localhost:5443/chat"),
            rabbit_url: var("RABBIT_URL", "amqp://forge:forge@localhost:5672/%2f"),
            identity_addr: var("IDENTITY_ADDR", "localhost:9001"),
            tracker_addr: var("TRACKER_ADDR", "localhost:9002"),
            grpc_port: var("GRPC_PORT", "9003"),
            ws_port: var("WS_PORT", "8081"),
            keys_file: var("KEYS_FILE", "keys-cache.json"),
        }
    }
}

fn var(key: &str, fallback: &str) -> String {
    std::env::var(key)
        .ok()
        .filter(|v| !v.is_empty())
        .unwrap_or_else(|| fallback.to_string())
}
