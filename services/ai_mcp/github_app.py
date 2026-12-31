"""Acts on GitHub as the Forge GitHub App, only to ask for a review of a pull request.

The App needs Pull requests: write and Contents: write on the repository.
"""

import time

import httpx
import jwt

LABEL = "ai-review"  # adding it starts the review job on a pull request that is already ready
MARK_READY = """mutation($id: ID!) {
  markPullRequestReadyForReview(input: {pullRequestId: $id}) { clientMutationId }
}"""


class GitHubError(Exception):
    """permanent means trying again cannot help."""

    def __init__(self, message: str, permanent: bool = False):
        super().__init__(message)
        self.permanent = permanent


class GitHubApp:
    def __init__(self, app_id: str, private_key: str, api_url: str, transport=None):
        self._app_id = app_id
        self._private_key = private_key
        self._api_url = api_url.rstrip("/")
        self._transport = transport  # tests replace the network

    async def request_review(self, repo: str, number: int) -> str:
        """Marks a draft ready, or labels a ready one. Returns what it did."""
        headers = {
            "Accept": "application/vnd.github+json",
            "Authorization": f"Bearer {self._app_jwt()}",
        }
        async with httpx.AsyncClient(
            base_url=self._api_url, headers=headers, timeout=15, transport=self._transport
        ) as client:
            installation = await self._send(client, "GET", f"/repos/{repo}/installation")
            token = await self._send(
                client, "POST", f"/app/installations/{installation['id']}/access_tokens"
            )
            client.headers["Authorization"] = f"Bearer {token['token']}"

            pull = await self._send(client, "GET", f"/repos/{repo}/pulls/{number}", gone=True)
            if pull["state"] != "open":
                return "the pull request is closed, nothing to do"
            if pull["draft"]:
                body = {"query": MARK_READY, "variables": {"id": pull["node_id"]}}
                answer = await self._send(client, "POST", "/graphql", json=body)
                if answer.get("errors"):
                    raise GitHubError(str(answer["errors"][0].get("message", "GraphQL error"))[:200])
                return "marked ready for review"
            # Remove it first: GitHub only reports a label that is newly added.
            await self._send(
                client, "DELETE", f"/repos/{repo}/issues/{number}/labels/{LABEL}", missing_ok=True
            )
            await self._send(
                client, "POST", f"/repos/{repo}/issues/{number}/labels", json={"labels": [LABEL]}
            )
            return f"added the {LABEL} label"

    def _app_jwt(self) -> str:
        now = int(time.time())
        claims = {"iss": self._app_id, "iat": now - 60, "exp": now + 540}
        try:
            return jwt.encode(claims, self._private_key, algorithm="RS256")
        except (ValueError, jwt.PyJWTError):
            raise GitHubError("the GitHub App private key cannot be read") from None

    async def _send(self, client, method, path, gone=False, missing_ok=False, **kwargs):
        try:
            reply = await client.request(method, path, **kwargs)
        except httpx.TransportError as err:
            raise GitHubError(f"GitHub cannot be reached ({type(err).__name__})") from None
        if missing_ok and reply.status_code == 404:
            return None
        if reply.is_success:
            return reply.json() if reply.content else None
        # Only a missing or refused pull request is final; bad credentials can be fixed.
        final = reply.status_code == 422 or (gone and reply.status_code == 404)
        raise GitHubError(f"GitHub answered {reply.status_code} to {method} {path}", final)
