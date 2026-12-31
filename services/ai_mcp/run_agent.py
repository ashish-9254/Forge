"""Runs a scheduled agent once, now: python run_agent.py standup|nudge"""

import asyncio
import logging
import sys

from config import Config
from main import create_nudge, create_standup

AGENTS = {"standup": create_standup, "nudge": create_nudge}


async def main(name: str) -> None:
    agent = AGENTS[name](Config.from_env())
    if agent is None:
        sys.exit(1)  # the log says which setting is missing
    await agent.run(manual=True)


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    logging.getLogger("httpx").setLevel(logging.WARNING)
    if len(sys.argv) != 2 or sys.argv[1] not in AGENTS:
        sys.exit("usage: python run_agent.py standup|nudge")
    asyncio.run(main(sys.argv[1]))
