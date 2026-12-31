"""Reads events from RabbitMQ, one at a time, and hands them to an agent.

Each agent has its own queue, so one that is waiting to retry never holds up another.
"""

import asyncio
import logging

import aio_pika
from google.protobuf.message import DecodeError

from stubs import events_pb2

log = logging.getLogger("ai_mcp")

EXCHANGE = "forge.events"
RETRY_SECONDS = 5
RECONNECT_SECONDS = 3


async def deliver(message, handle, retry_seconds: float = RETRY_SECONDS) -> None:
    event = events_pb2.EventEnvelope()
    try:
        event.ParseFromString(message.body)
    except DecodeError:
        log.error("dropping a message that is not an event")
        await message.reject(requeue=False)
        return
    try:
        await handle(event)
    except Exception as err:
        log.warning("event %s will be retried: %s", event.event_id, str(err)[:300])
        await asyncio.sleep(retry_seconds)
        await message.nack(requeue=True)
        return
    await message.ack()


async def consume(url: str, queue: str, key: str, handle, retry_seconds: float = RETRY_SECONDS):
    """Runs until cancelled. The MCP server keeps working while RabbitMQ is away."""
    while True:
        try:
            connection = await aio_pika.connect_robust(url)
            async with connection:
                channel = await connection.channel()
                await channel.set_qos(prefetch_count=1)
                exchange = await channel.declare_exchange(
                    EXCHANGE, aio_pika.ExchangeType.TOPIC, durable=True
                )
                declared = await channel.declare_queue(queue, durable=True)
                await declared.bind(exchange, key)
                log.info("consuming %s from %s", key, queue)
                async with declared.iterator() as messages:
                    async for message in messages:
                        await deliver(message, handle, retry_seconds)
        except Exception as err:  # never the URL: it holds the password
            log.warning("RabbitMQ: %s; reconnecting", type(err).__name__)
        await asyncio.sleep(RECONNECT_SECONDS)
