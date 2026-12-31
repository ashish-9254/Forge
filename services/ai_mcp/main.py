"""The AI/MCP service: an MCP server for mentors, and the agents."""

import asyncio
import logging
from zoneinfo import ZoneInfo

import uvicorn
from mcp.server import MCPServer
from mcp.server.transport_security import TransportSecuritySettings

import consumer
import prompts
import schedule
import tools
import writes
from auth import PatAuth
from backend import Backend
from bot import Bot
from config import Config
from llm import LLM
from nudge import Nudge
from standup import Standup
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


def create_bot(config: Config, token: str) -> Bot:
    backend = Backend(config.identity_addr, config.tracker_addr)
    return Bot(backend, config.tracker_addr, token)


def create_llm(config: Config) -> LLM | None:
    if not (config.llm_base_url and config.llm_model):
        return None
    return LLM(config.llm_base_url, config.llm_api_key, config.llm_model)


def create_triage(config: Config) -> Triage | None:
    llm = create_llm(config)
    if not (config.triage_token and llm):
        log.warning("Triage is off: set TRIAGE_BOT_TOKEN, LLM_BASE_URL and LLM_MODEL")
        return None
    return Triage(create_bot(config, config.triage_token), llm)


# Standup and Nudge work without a model: they then post their plain text.
def create_standup(config: Config) -> Standup | None:
    if not config.standup_token:
        log.warning("Standup is off: set STANDUP_BOT_TOKEN")
        return None
    bot = create_bot(config, config.standup_token)
    return Standup(bot, config.chat_addr, create_llm(config), ZoneInfo(config.timezone))


def create_nudge(config: Config) -> Nudge | None:
    if not config.nudge_token:
        log.warning("Nudge is off: set NUDGE_BOT_TOKEN")
        return None
    bot = create_bot(config, config.nudge_token)
    return Nudge(bot, create_llm(config), ZoneInfo(config.timezone))


def start_agents(config: Config) -> list[asyncio.Task]:
    jobs = []
    if triage := create_triage(config):
        jobs.append(consumer.consume(config.rabbit_url, triage.handle))
    zone = ZoneInfo(config.timezone)
    if standup := create_standup(config):
        jobs.append(schedule.daily("Standup", config.standup_time, zone, standup.run))
    if nudge := create_nudge(config):
        jobs.append(schedule.daily("Nudge", config.nudge_time, zone, nudge.run))
    return [asyncio.create_task(job) for job in jobs]


async def run(config: Config) -> None:
    server = uvicorn.Server(uvicorn.Config(create_app(config), host=config.host, port=config.port))
    agents = start_agents(config)
    try:
        await server.serve()
    finally:
        for agent in agents:
            agent.cancel()


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)
    asyncio.run(run(Config.from_env()))
