"""Runs a job once a day at a local time."""

import asyncio
import logging
from datetime import datetime, timedelta
from zoneinfo import ZoneInfo

log = logging.getLogger("ai_mcp")

# Sleeping in short steps keeps the time right after the computer has been suspended.
STEP_SECONDS = 60


def next_time(now: datetime, at: str) -> datetime:
    """The next "HH:MM" after now, in now's time zone."""
    hour, minute = (int(part) for part in at.split(":"))
    due = now.replace(hour=hour, minute=minute, second=0, microsecond=0)
    return due if due > now else due + timedelta(days=1)


async def daily(name: str, at: str, zone: ZoneInfo, job) -> None:
    """Runs until cancelled. A time that passed while the service was off is skipped."""
    while True:
        due = next_time(datetime.now(zone), at)
        log.info("%s runs next at %s", name, due.strftime("%Y-%m-%d %H:%M %Z"))
        while (left := (due - datetime.now(zone)).total_seconds()) > 0:
            await asyncio.sleep(min(left, STEP_SECONDS))
        try:
            await job()
        except Exception:
            log.exception("%s failed; it will run again tomorrow", name)
