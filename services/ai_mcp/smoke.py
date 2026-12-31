"""One end-to-end check of this service against the running stack: python smoke.py

It rebuilds the compose stack with test settings, plays the parts of GitHub and the model itself,
checks every feature, and restores your settings afterwards. It leaves test data in the dev
databases: a project, a few tasks and some bots. Never run it against real data.
"""

import base64
import hashlib
import hmac
import json
import os
import subprocess
import sys
import threading
import time
import uuid
from datetime import date, timedelta
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import grpc
import httpx
from cryptography.hazmat.primitives import serialization
from cryptography.hazmat.primitives.asymmetric import rsa

from stubs import chat_pb2, chat_pb2_grpc, identity_pb2, identity_pb2_grpc
from stubs import tracker_pb2 as pb, tracker_pb2_grpc

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
FAKE_PORT = 8097
MCP_URL = "http://localhost:8082/mcp"
GATEWAY = "http://localhost:8080"
SECRET = "smoke-secret"
PASSWORD = os.getenv("SMOKE_PASSWORD", "admin12345")
AGENT_SCOPES = ["tasks:read", "tasks:write", "agents:log"]

results: list[bool] = []
github = {"calls": [], "draft": True, "head": "a" * 40, "reviews": [], "repo": "", "title": ""}


def check(name: str, ok, detail="") -> bool:
    results.append(bool(ok))
    print(f"{'PASS' if ok else 'FAIL'}  {name}" + ("" if ok else f"  {str(detail)[:300]}"))
    return bool(ok)


def wait_for(get, seconds: int = 45):
    """Calls get until it returns something true, or gives up and returns the last answer."""
    end = time.time() + seconds
    while True:
        try:
            found = get()
        except (grpc.RpcError, httpx.HTTPError, KeyError, IndexError) as err:
            found, last = None, err
        else:
            last = found
        if found or time.time() > end:
            return found
        time.sleep(1)


class Fake(BaseHTTPRequestHandler):
    """A stand-in for the model and for the parts of GitHub's API that are used."""

    def _answer(self, status: int, body=None):
        data = json.dumps(body).encode() if body is not None else b""
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def _body(self):
        length = int(self.headers.get("content-length") or 0)
        return json.loads(self.rfile.read(length)) if length else {}

    def do_GET(self):
        path = self.path.split("?")[0]
        github["calls"].append(f"GET {path}")
        if path.endswith("/installation"):
            return self._answer(200, {"id": 1})
        if path.endswith("/files"):
            return self._answer(200, [{"filename": "a.py", "patch": "@@ -0,0 +1,2 @@\n+one\n+two"}])
        head = {"sha": github["head"], "ref": "work"}
        pull = {"state": "open", "draft": github["draft"], "node_id": "PR_1", "head": head}
        return self._answer(200, pull | {"title": github["title"]})

    def do_DELETE(self):
        github["calls"].append(f"DELETE {self.path}")
        self._answer(404, {})

    def do_POST(self):
        body = self._body()
        github["calls"].append(f"POST {self.path}")
        if self.path.endswith("/chat/completions"):
            if "review a pull request" in body["messages"][0]["content"]:
                note = {"path": "a.py", "line": 2, "comment": "Stand-in note."}
                text = json.dumps({"summary": "1. cannot tell (stand-in)", "notes": [note]})
            else:
                text = '{"type": "bug", "priority": "high", "labels": [], "reason": "Stand-in."}'
            return self._answer(200, {"choices": [{"message": {"content": text}}]})
        if self.path.endswith("/access_tokens"):
            return self._answer(201, {"token": "stand-in"})
        if self.path == "/graphql":
            github["draft"] = False
        if self.path.endswith("/reviews"):
            github["reviews"].append(body)
        return self._answer(200, {})

    def log_message(self, *args):
        pass


def compose(*args: str, env: dict | None = None) -> None:
    done = subprocess.run(
        ["docker", "compose", *args], cwd=ROOT, env=env, capture_output=True, text=True
    )
    if done.returncode:
        sys.exit(f"docker compose {' '.join(args)} failed:\n{done.stderr[-2000:]}")


def bearer(token: str) -> tuple:
    return (("authorization", f"Bearer {token}"),)


def mcp(pat: str, method: str, params: dict) -> httpx.Response:
    headers = {"Accept": "application/json, text/event-stream"}
    if pat:
        headers["Authorization"] = f"Bearer {pat}"
    body = {"jsonrpc": "2.0", "id": 1, "method": method, "params": params}
    return httpx.post(MCP_URL, json=body, headers=headers, timeout=30)


def tool(pat: str, name: str, **arguments) -> dict:
    result = mcp(pat, "tools/call", {"name": name, "arguments": arguments}).json()["result"]
    if result.get("isError"):
        return {"error": result["content"][0]["text"]}
    return result["structuredContent"]


def webhook(event: str, payload: dict) -> int:
    body = json.dumps(payload).encode()
    headers = {
        "X-GitHub-Delivery": str(uuid.uuid4()),
        "X-GitHub-Event": event,
        "X-Hub-Signature-256": "sha256=" + hmac.new(SECRET.encode(), body, hashlib.sha256).hexdigest(),
        "Content-Type": "application/json",
    }
    return httpx.post(f"{GATEWAY}/webhooks/github", content=body, headers=headers, timeout=15).status_code


def pull_event(action: str, task: str) -> dict:
    repo = github["repo"]
    pull = {
        "number": 1,
        "html_url": f"https://github.com/{repo}/pull/1",
        "title": github["title"],
        "state": "open",
        "draft": github["draft"],
        "merged": False,
        "head": {"ref": f"{task.lower()}-work", "sha": github["head"]},
    }
    return {"action": action, "number": 1, "pull_request": pull, "repository": {"full_name": repo}}


def run_script(path: Path, args: list[str], env: dict) -> subprocess.CompletedProcess:
    return subprocess.run(
        [sys.executable, str(path), *args], cwd=HERE, env=env, capture_output=True, text=True,
        timeout=180,
    )


def checks() -> None:
    identity = identity_pb2_grpc.IdentityServiceStub(grpc.insecure_channel("localhost:9001"))
    tracker = tracker_pb2_grpc.TrackerServiceStub(grpc.insecure_channel("localhost:9002"))
    chat = chat_pb2_grpc.ChatServiceStub(grpc.insecure_channel("localhost:9003"))

    def login(name: str):
        email = f"{name}@forge.local"
        return identity.Login(identity_pb2.LoginRequest(email=email, password=PASSWORD), timeout=10)

    admin, riya, aman = login("admin"), login("riya"), login("aman")
    boss, mentor, dev = bearer(admin.access_token), bearer(riya.access_token), bearer(aman.access_token)

    def bot(name: str, scopes: list[str]):
        request = identity_pb2.CreateBotMemberRequest(name=name, scopes=scopes, expires_in_days=1)
        return identity.CreateBotMember(request, metadata=boss, timeout=10)

    bots = {name: bot(f"Smoke {name}", AGENT_SCOPES) for name in ("triage", "standup", "nudge", "github")}
    reviewer = bot("Smoke review job", ["tasks:read"])

    key = rsa.generate_private_key(public_exponent=65537, key_size=2048).private_bytes(
        serialization.Encoding.PEM,
        serialization.PrivateFormat.PKCS8,
        serialization.NoEncryption(),
    )
    fake_from_docker = f"http://host.docker.internal:{FAKE_PORT}"
    settings = {
        "GATEWAY_SECRET": SECRET,
        "GITHUB_WEBHOOK_SECRET": SECRET,
        "TRIAGE_BOT_ID": bots["triage"].member.id,
        "TRIAGE_BOT_TOKEN": bots["triage"].token,
        "STANDUP_BOT_TOKEN": bots["standup"].token,
        "NUDGE_BOT_TOKEN": bots["nudge"].token,
        "GITHUB_BOT_TOKEN": bots["github"].token,
        "GITHUB_APP_ID": "1",
        "GITHUB_APP_PRIVATE_KEY_B64": base64.b64encode(key).decode(),
        "GITHUB_API_URL": fake_from_docker,
        "LLM_BASE_URL": f"{fake_from_docker}/v1",
        "LLM_MODEL": "stand-in",
        "LLM_API_KEY": "unused",
    }
    print("restarting the stack with test settings ...")
    compose("up", "-d", "--wait", env=os.environ | settings)
    time.sleep(8)  # the agents declare their queues

    # --- MCP ---
    check("MCP refuses a request without a token", mcp("", "tools/list", {}).status_code == 401)
    pat = identity.CreatePersonalAccessToken(
        identity_pb2.CreatePatRequest(name="smoke", scopes=["tasks:read", "tasks:write"], expires_in_days=1),
        metadata=mentor,
        timeout=10,
    ).token
    names = {t["name"] for t in mcp(pat, "tools/list", {}).json()["result"]["tools"]}
    check("MCP lists the ten tools", len(names) == 10, sorted(names))

    key_name = "S" + uuid.uuid4().hex[:4].upper()
    github["repo"] = f"forge-smoke/{key_name.lower()}"
    project = tracker.CreateProject(
        pb.CreateProjectRequest(key=key_name, name=f"Smoke {key_name}", github_repo=github["repo"], lead_id=riya.member.id),
        metadata=boss,
        timeout=10,
    )
    tracker.AddProjectMember(
        pb.AddProjectMemberRequest(project=key_name, member_id=aman.member.id, role=pb.PROJECT_ROLE_DEVELOPER),
        metadata=boss,
        timeout=10,
    )

    made = tool(pat, "create_task", project=key_name, title="Review flow", type="feature", acceptance_criteria="- It works")
    task = made.get("key", "")
    check("create_task", task, made)
    given = tool(pat, "handoff", task=task, developer=aman.member.id)
    check("handoff", given.get("state") == "todo", given)
    updated = tool(pat, "update_task", task=task, priority="low")
    check("update_task", updated.get("changed") == ["priority"], updated)
    noted = tool(pat, "add_comment", task=task, body="Smoke note", visibility="internal")
    check("add_comment", noted.get("id"), noted)
    mine = tool(pat, "list_tasks", project=key_name, assignee=aman.member.id)
    check("list_tasks", [t["key"] for t in mine.get("tasks", [])] == [task], mine)
    found = tool(pat, "search", query="Review flow", project=key_name)
    check("search", found.get("tasks"), found)
    listed = tool(pat, "list_project_members", project=key_name)
    check("list_project_members", len(listed.get("members", [])) == 2, listed)
    projects = tool(pat, "list_projects")
    check("list_projects", any(p["key"] == key_name for p in projects.get("projects", [])), projects)
    my = tool(pat, "my_tasks")
    check("my_tasks", "tasks" in my, my)
    prompt = mcp(pat, "prompts/get", {"name": "review_task", "arguments": {"task": task}}).json()
    check("review_task prompt", "1. It works" in str(prompt), prompt)

    def comments(of: str) -> list[dict]:
        return tool(pat, "get_task", task=of).get("comments", [])

    # --- Triage ---
    seen = wait_for(lambda: [c for c in comments(task) if "Triage suggestion" in c["body"]])
    check("Triage posts an internal suggestion", seen and seen[0]["visibility"] == "internal", seen)

    # --- GitHub: submit for review ---
    github["title"] = f"{task} review flow"
    status = webhook("pull_request", pull_event("opened", task))
    check("Gateway accepts the pull request webhook", status == 204, status)
    tracker.UpdateTask(pb.UpdateTaskRequest(task=task, state=pb.TASK_STATE_IN_PROGRESS), metadata=dev, timeout=10)
    tracker.SubmitForReview(pb.SubmitForReviewRequest(task=task), metadata=dev, timeout=10)
    check("the draft pull request is marked ready", wait_for(lambda: "POST /graphql" in github["calls"]), github["calls"][-5:])

    run = {
        "name": "ci", "head_sha": github["head"], "status": "completed", "conclusion": "success",
        "html_url": f"https://github.com/{github['repo']}/actions/runs/1",
        "run_started_at": "2027-01-01T00:00:00Z", "updated_at": "2027-01-01T00:01:00Z",
        "pull_requests": [{"number": 1}],
    }
    webhook("workflow_run", {"workflow_run": run, "repository": {"full_name": github["repo"]}})

    def pull_request() -> dict:
        return tool(pat, "get_task", task=task)["pull_requests"][0]

    check("the CI result reaches the task", wait_for(lambda: pull_request()["ci_runs"]), pull_request())

    # --- the review job ---
    job = run_script(
        HERE / "review_job" / "review.py",
        [],
        os.environ | {
            "GITHUB_TOKEN": "stand-in", "GITHUB_REPOSITORY": github["repo"], "PR_NUMBER": "1",
            "GITHUB_API_URL": f"http://127.0.0.1:{FAKE_PORT}", "FORGE_URL": GATEWAY,
            "FORGE_REVIEW_TOKEN": reviewer.token, "LLM_MODEL": "stand-in",
            "LLM_BASE_URL": f"http://127.0.0.1:{FAKE_PORT}/v1", "LLM_API_KEY": "unused",
        },
    )
    posted = github["reviews"][-1] if github["reviews"] else {}
    check("the review job posts a comment-only review", job.returncode == 0 and posted.get("event") == "COMMENT", job.stderr)
    claims = identity.ValidatePersonalAccessToken(identity_pb2.ValidatePatRequest(token=reviewer.token), timeout=10)
    try:
        tracker.GetTask(pb.GetTaskRequest(task=task), metadata=bearer(claims.access_token), timeout=10)
        check("the review token cannot read tasks", False, "it could")
    except grpc.RpcError as err:
        check("the review token cannot read tasks", err.code() == grpc.StatusCode.NOT_FOUND, err.code())
    review = {
        "html_url": f"https://github.com/{github['repo']}/pull/1#review-1", "commit_id": github["head"],
        "body": posted.get("body", ""), "user": {"type": "Bot"},
    }
    webhook("pull_request_review", {"action": "submitted", "review": review, "pull_request": {"number": 1}, "repository": {"full_name": github["repo"]}})
    got = wait_for(lambda: pull_request()["review"])
    check("the AI review reaches the task", got and got["notes_count"] == 1, got)

    # --- a new push, then a re-review ---
    github["head"] = "b" * 40
    webhook("pull_request", pull_event("synchronize", task))
    check("an older review shows as stale", wait_for(lambda: pull_request()["review"]["stale"]))
    tracker.RequestReReview(pb.RequestReReviewRequest(task=task), metadata=dev, timeout=10)
    label = f"POST /repos/{github['repo']}/issues/1/labels"
    check("a re-review adds the ai-review label", wait_for(lambda: label in github["calls"]), github["calls"][-5:])
    done = tracker.ApproveTask(pb.ApproveTaskRequest(task=task), metadata=mentor, timeout=10)
    check("the mentor approves the task", done.summary.state == pb.TASK_STATE_DONE, done.summary.state)

    # --- Nudge and Standup, run now ---
    yesterday = (date.today() - timedelta(days=2)).isoformat()
    late = tool(pat, "create_task", project=key_name, title="Late task", type="chore", due_date=yesterday)["key"]
    tool(pat, "handoff", task=late, developer=aman.member.id)
    local = {k: v for k, v in os.environ.items() if not k.startswith("LLM_")}  # plain text
    local |= {"NUDGE_BOT_TOKEN": bots["nudge"].token, "STANDUP_BOT_TOKEN": bots["standup"].token}
    for agent in ("nudge", "standup"):
        ran = run_script(HERE / "run_agent.py", [agent], local)
        check(f"{agent} runs", ran.returncode == 0, ran.stderr[-600:])
    reminded = [c for c in comments(late) if "a reminder" in c["body"]]
    check("Nudge reminds the assignee of an overdue task", reminded and reminded[0]["visibility"] == "public", comments(late))

    def standup_posted():
        room = chat.GetChannel(chat_pb2.GetChannelRequest(project_id=project.id), metadata=mentor, timeout=10)
        page = chat.ListMessages(chat_pb2.ListMessagesRequest(channel_id=room.id), metadata=mentor, timeout=10)
        return any("Standup for" in m.body_md for m in page.messages)

    check("Standup posts in the project's chat room", wait_for(standup_posted, 20))

    runs = tracker.ListAgentRuns(pb.ListAgentRunsRequest(project=key_name, page_size=100), metadata=mentor, timeout=10).runs
    good = {r.agent for r in runs if r.status == pb.RUN_STATUS_SUCCEEDED}
    wanted = {pb.AGENT_KIND_TRIAGE, pb.AGENT_KIND_REVIEW, pb.AGENT_KIND_STANDUP, pb.AGENT_KIND_NUDGE}
    check("all four agents logged a successful run", wanted <= good, [(r.agent, r.status, r.error) for r in runs])

    # --- Identity stopped ---
    compose("stop", "identity")
    try:
        status = mcp(pat, "tools/list", {}).status_code
        check("with Identity stopped, MCP answers 503", status == 503, status)
        kept = tracker.GetTask(pb.GetTaskRequest(task=task), metadata=mentor, timeout=10)
        check("with Identity stopped, names still show", kept.summary.assignee.display_name)
    finally:
        compose("start", "identity")


def main() -> None:
    fake = ThreadingHTTPServer(("0.0.0.0", FAKE_PORT), Fake)
    threading.Thread(target=fake.serve_forever, daemon=True).start()
    for name in ("IDENTITY_ADDR", "TRACKER_ADDR", "CHAT_ADDR"):
        os.environ.pop(name, None)
    print("building and starting the stack ...")
    compose("up", "-d", "--build", "--wait")
    try:
        checks()
    finally:
        print("restoring your settings ...")
        compose("up", "-d", "--wait")
        fake.shutdown()
    print(f"\n{sum(results)} of {len(results)} checks passed")
    sys.exit(0 if all(results) else 1)


if __name__ == "__main__":
    main()
