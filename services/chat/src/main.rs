mod config;
mod consumer;
mod contracts;
mod handler;
mod store;

use sqlx::postgres::PgPoolOptions;

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    tracing_subscriber::fmt().init();
    let config = config::Config::load();

    let pool = PgPoolOptions::new()
        .max_connections(10)
        .connect(&config.db_url)
        .await?;
    sqlx::migrate!().run(&pool).await?;
    tracing::info!("chat started");

    tokio::select! {
        () = consumer::run(config.rabbit_url, pool) => {}
        result = tokio::signal::ctrl_c() => result?,
    }
    tracing::info!("chat stopped");
    Ok(())
}
