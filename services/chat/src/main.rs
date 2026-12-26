mod api;
mod auth;
mod config;
mod consumer;
mod contracts;
mod handler;
mod identity;
mod queries;
mod store;

use std::sync::Arc;

use sqlx::postgres::PgPoolOptions;
use tonic::transport::Server;

use crate::contracts::chat::chat_service_server::ChatServiceServer;

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    tracing_subscriber::fmt().init();
    let config = config::Config::load();

    let pool = PgPoolOptions::new()
        .max_connections(10)
        .connect(&config.db_url)
        .await?;
    sqlx::migrate!().run(&pool).await?;

    let identity = identity::Identity::new(&config.identity_addr)?;
    let keys = Arc::new(auth::Keys::new(identity.clone(), config.keys_file));
    keys.load().await;

    let api = api::Api {
        pool: pool.clone(),
        keys,
        identity,
    };
    let addr = format!("0.0.0.0:{}", config.grpc_port).parse()?;
    let server = Server::builder()
        .add_service(ChatServiceServer::new(api))
        .serve_with_shutdown(addr, async {
            let _ = tokio::signal::ctrl_c().await;
        });
    tracing::info!(%addr, "chat started");

    tokio::select! {
        () = consumer::run(config.rabbit_url, pool) => {}
        result = server => result?,
    }
    tracing::info!("chat stopped");
    Ok(())
}
