"""The AI/MCP service: an MCP server for mentors, and the agents."""

import asyncio
import base64
import binascii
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
from github_app import GitHubApp
from llm import LLM
from nudge import Nudge
from pr_ready import PullRequestReady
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


def create_pr_ready(config: Config) -> PullRequestReady | None:
    if not (config.github_bot_token and config.github_app_id and config.github_app_key):
        log.warning(
            "GitHub is off: set GITHUB_BOT_TOKEN, GITHUB_APP_ID and GITHUB_APP_PRIVATE_KEY_B64"
        )
        return None
    try:
        key = base64.b64decode(config.github_app_key, validate=True).decode()
    except (binascii.Error, UnicodeDecodeError):
        log.error("GitHub is off: GITHUB_APP_PRIVATE_KEY_B64 is not base64 of a .pem file")
        return None
    github = GitHubApp(config.github_app_id, key, config.github_api_url)
    return PullRequestReady(create_bot(config, config.github_bot_token), github)


def start_agents(config: Config) -> list[asyncio.Task]:
    jobs = []
    rabbit = config.rabbit_url
    if triage := create_triage(config):
        jobs.append(consumer.consume(rabbit, "ai_mcp.q", "task.created", triage.handle))
    if ready := create_pr_ready(config):
        key = "task.submitted_for_review"
        jobs.append(consumer.consume(rabbit, "ai_mcp.review.q", key, ready.handle, 60))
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
