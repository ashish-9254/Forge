"""The AI/MCP service: an MCP server for mentors, and the agents that react to events."""

import asyncio
import logging

import uvicorn
from mcp.server import MCPServer
from mcp.server.transport_security import TransportSecuritySettings

import consumer
import prompts
import tools
import writes
from auth import PatAuth
from backend import Backend
from bot import Bot
from config import Config
from llm import LLM
from triage import Triage

log = logging.getLogger("ai_mcp")


def create_app(config: Config):
    backend = Backend(config.identity_addr, config.tracker_addr)
    server = MCPServer("forge", instructions="Tasks and projects of IMG Forge.")
    tools.register(server, backend)
    writes.register(server, backend)
    prompts.register(server, backend)
    app = server.streamable_http_app(
        stateless_http=True,  # no sessions, so every request carries its own token
        json_response=True,
        transport_security=TransportSecuritySettings(allowed_hosts=config.allowed_hosts),
    )
    return PatAuth(app, backend)


def create_triage(config: Config) -> Triage | None:
    needed = {
        "TRIAGE_BOT_TOKEN": config.triage_token,
        "LLM_BASE_URL": config.llm_base_url,
        "LLM_MODEL": config.llm_model,
    }
    missing = [name for name, value in needed.items() if not value]
    if missing:
        log.warning("Triage is off: set %s", ", ".join(missing))
        return None
    backend = Backend(config.identity_addr, config.tracker_addr)
    bot = Bot(backend, config.tracker_addr, config.triage_token)
    return Triage(bot, LLM(config.llm_base_url, config.llm_api_key, config.llm_model))


async def run(config: Config) -> None:
    server = uvicorn.Server(uvicorn.Config(create_app(config), host=config.host, port=config.port))
    triage = create_triage(config)
    consuming = None
    if triage:
        consuming = asyncio.create_task(consumer.consume(config.rabbit_url, triage.handle))
    try:
        await server.serve()
    finally:
        if consuming:
            consuming.cancel()


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)
    asyncio.run(run(Config.from_env()))
