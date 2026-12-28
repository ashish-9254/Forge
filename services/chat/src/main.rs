mod api;
mod auth;
mod config;
mod consumer;
mod contracts;
mod handler;
mod hub;
mod identity;
mod queries;
mod store;
mod tracker;

use std::sync::Arc;

use sqlx::postgres::PgPoolOptions;
use tokio::net::TcpListener;
use tokio::signal::unix::{SignalKind, signal};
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

    let tracker = tracker::Tracker::new(&config.tracker_addr)?;
    let hub = Arc::new(hub::Hub::default());
    let api = Arc::new(api::Api {
        pool: pool.clone(),
        keys,
        identity,
        tracker,
        hub: hub.clone(),
    });
    let addr = format!("0.0.0.0:{}", config.grpc_port).parse()?;
    let grpc = Server::builder()
        .add_service(ChatServiceServer::from_arc(api.clone()))
        .serve_with_shutdown(addr, stopped());

    let listener = TcpListener::bind(format!("0.0.0.0:{}", config.ws_port)).await?;
    let sockets = api::socket::router(api, hub.clone());
    tracing::info!(grpc = %addr, websocket = %listener.local_addr()?, "chat started");

    tokio::select! {
        () = consumer::run(config.rabbit_url, pool, hub) => {}
        result = grpc => result?,
        result = axum::serve(listener, sockets) => result?,
    }
    tracing::info!("chat stopped");
    Ok(())
}

/// Ctrl-C in a terminal, or SIGTERM from `docker stop`.
async fn stopped() {
    let Ok(mut terminate) = signal(SignalKind::terminate()) else {
        let _ = tokio::signal::ctrl_c().await;
        return;
    };
    tokio::select! {
        _ = tokio::signal::ctrl_c() => {}
        _ = terminate.recv() => {}
    }
}
