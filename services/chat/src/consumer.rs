//! Reads chat.q one event at a time, in order, and reconnects if RabbitMQ goes away.

use std::sync::Arc;
use std::time::Duration;

use futures_util::StreamExt;
use lapin::options::{
    BasicAckOptions, BasicConsumeOptions, BasicNackOptions, BasicQosOptions,
    ExchangeDeclareOptions, QueueBindOptions, QueueDeclareOptions,
};
use lapin::types::FieldTable;
use lapin::{Connection, ConnectionProperties, ExchangeKind};
use sqlx::PgPool;

use crate::api::push;
use crate::handler::{self, Error};
use crate::hub::Hub;

const EXCHANGE: &str = "forge.events";
const QUEUE: &str = "chat.q";

/// Add a key here only together with the code that handles it.
const KEYS: [&str; 14] = [
    "member.created",
    "member.updated",
    "member.deactivated",
    "member.roles_changed",
    "project.created",
    "project.updated",
    "project.member_added",
    "project.member_removed",
    "task.created",
    "task.renamed",
    "task.handed_off",
    "task.state_changed",
    "task.submitted_for_review",
    "task.approved",
];

pub async fn run(url: String, pool: PgPool, hub: Arc<Hub>) {
    loop {
        if let Err(e) = consume(&url, &pool, &hub).await {
            tracing::warn!(error = %e, "event consumer stopped; reconnecting in 3s");
        }
        tokio::time::sleep(Duration::from_secs(3)).await;
    }
}

async fn consume(url: &str, pool: &PgPool, hub: &Hub) -> Result<(), lapin::Error> {
    let conn = Connection::connect(url, ConnectionProperties::default()).await?;
    let channel = conn.create_channel().await?;
    let durable_exchange = ExchangeDeclareOptions {
        durable: true,
        ..Default::default()
    };
    channel
        .exchange_declare(
            EXCHANGE.into(),
            ExchangeKind::Topic,
            durable_exchange,
            FieldTable::default(),
        )
        .await?;
    let durable_queue = QueueDeclareOptions {
        durable: true,
        ..Default::default()
    };
    channel
        .queue_declare(QUEUE.into(), durable_queue, FieldTable::default())
        .await?;
    for key in KEYS {
        channel
            .queue_bind(
                QUEUE.into(),
                EXCHANGE.into(),
                key.into(),
                QueueBindOptions::default(),
                FieldTable::default(),
            )
            .await?;
    }
    channel.basic_qos(1, BasicQosOptions::default()).await?;
    let mut deliveries = channel
        .basic_consume(
            QUEUE.into(),
            "".into(),
            BasicConsumeOptions::default(),
            FieldTable::default(),
        )
        .await?;
    tracing::info!(queue = QUEUE, "consuming events");

    while let Some(delivery) = deliveries.next().await {
        let delivery = delivery?;
        let properties = &delivery.properties;
        let id = properties
            .message_id()
            .as_ref()
            .map(|s| s.as_str())
            .unwrap_or("");
        let kind = properties.kind().as_ref().map(|s| s.as_str()).unwrap_or("");
        match handler::handle(pool, &delivery.data).await {
            Ok(notices) => {
                push::notify(pool, hub, notices).await;
                tracing::info!(event_id = id, r#type = kind, "event handled");
                delivery.ack(BasicAckOptions::default()).await?;
            }
            Err(Error::Permanent(reason)) => {
                tracing::error!(event_id = id, r#type = kind, %reason, "dropping event");
                let drop = BasicNackOptions {
                    requeue: false,
                    ..Default::default()
                };
                delivery.nack(drop).await?;
            }
            Err(Error::Database(e)) => {
                tracing::warn!(event_id = id, r#type = kind, error = %e, "event failed; will retry");
                tokio::time::sleep(Duration::from_secs(1)).await;
                let again = BasicNackOptions {
                    requeue: true,
                    ..Default::default()
                };
                delivery.nack(again).await?;
            }
        }
    }
    Ok(())
}
