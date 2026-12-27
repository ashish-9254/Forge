"""Settings, all from environment variables with local development defaults."""

import os
from dataclasses import dataclass


def _list(name: str, default: str) -> list[str]:
    return [item.strip() for item in os.getenv(name, default).split(",") if item.strip()]


@dataclass(frozen=True)
class Config:
    identity_addr: str
    tracker_addr: str
    host: str
    port: int
    allowed_hosts: list[str]  # Host headers accepted (DNS rebinding protection)

    @staticmethod
    def from_env() -> "Config":
        return Config(
            identity_addr=os.getenv("IDENTITY_ADDR", "localhost:9001"),
            tracker_addr=os.getenv("TRACKER_ADDR", "localhost:9002"),
            host=os.getenv("MCP_HOST", "127.0.0.1"),
            port=int(os.getenv("MCP_PORT", "8082")),
            allowed_hosts=_list("MCP_ALLOWED_HOSTS", "localhost:*,127.0.0.1:*"),
        )
