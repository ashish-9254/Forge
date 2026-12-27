"""The AI/MCP service: an MCP server for mentors over Streamable HTTP."""

import logging

import uvicorn
from mcp.server import MCPServer
from mcp.server.transport_security import TransportSecuritySettings

import prompts
import tools
import writes
from auth import PatAuth
from backend import Backend
from config import Config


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


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s %(message)s")
    settings = Config.from_env()
    uvicorn.run(create_app(settings), host=settings.host, port=settings.port)
