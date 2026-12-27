from starlette.testclient import TestClient

from config import Config
from main import create_app


def test_a_request_without_a_good_token_is_refused(forge):
    assert forge.post("tools/list", token=None).status_code == 401
    assert forge.post("tools/list", token="some.login.jwt").status_code == 401
    assert forge.post("tools/list", token="forge_pat_wrong").status_code == 401
    assert forge.tracker.requests == []


def test_an_agent_token_is_refused(forge):
    assert forge.post("tools/list", token="forge_pat_bot").status_code == 403


def test_identity_down_is_503_not_401():
    nowhere = "127.0.0.1:1"
    app = create_app(Config(nowhere, nowhere, "127.0.0.1", 0, ["testserver"]))
    with TestClient(app) as client:
        reply = client.post("/mcp", json={}, headers={"Authorization": "Bearer forge_pat_x"})
    assert reply.status_code == 503


def test_a_mentor_sees_the_read_tools(forge):
    reply = forge.post("tools/list")
    assert reply.status_code == 200, reply.text
    assert {tool["name"] for tool in reply.json()["result"]["tools"]} == {
        "list_projects",
        "list_project_members",
        "list_tasks",
        "my_tasks",
        "search",
        "get_task",
    }
