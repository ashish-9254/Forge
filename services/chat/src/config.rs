//! Everything read from environment variables. The defaults are for local development only.

pub struct Config {
    pub db_url: String,
    pub rabbit_url: String,
}

impl Config {
    pub fn load() -> Self {
        Self {
            db_url: var("DB_URL", "postgres://forge:forge@localhost:5443/chat"),
            rabbit_url: var("RABBIT_URL", "amqp://forge:forge@localhost:5672/%2f"),
        }
    }
}

fn var(key: &str, fallback: &str) -> String {
    std::env::var(key)
        .ok()
        .filter(|v| !v.is_empty())
        .unwrap_or_else(|| fallback.to_string())
}
