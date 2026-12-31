"""When a task is submitted for review, asks GitHub to run the review on its pull request."""

import logging

import grpc

from bot import Bot
from github_app import GitHubApp, GitHubError
from stubs import tracker_pb2 as pb

log = logging.getLogger("ai_mcp")

MAX_ATTEMPTS = 10
HOPELESS = (grpc.StatusCode.NOT_FOUND, grpc.StatusCode.FAILED_PRECONDITION)


class PullRequestReady:
    def __init__(self, bot: Bot, github: GitHubApp):
        self.bot = bot
        self.github = github
        self._attempts: dict[str, int] = {}

    async def handle(self, event) -> None:
        """Raising puts the event back on the queue; returning acknowledges it."""
        if event.WhichOneof("payload") != "task_submitted_for_review":
            return
        sent = event.task_submitted_for_review
        cid = event.correlation_id or event.event_id
        try:
            run = await self.bot.start_run(
                pb.AGENT_KIND_REVIEW,
                event.event_id,
                {"repo": sent.github_repo, "pull_request": sent.pr_number},
                cid,
                task=sent.key,
            )
        except grpc.aio.AioRpcError as err:
            if err.code() == grpc.StatusCode.ALREADY_EXISTS:
                return
            if err.code() in HOPELESS:
                log.warning("no review for %s: %s", sent.key, err.details())
                return
            raise

        args = {"repo": sent.github_repo, "pull_request": sent.pr_number}
        try:
            action = await self.github.request_review(sent.github_repo, sent.pr_number)
        except GitHubError as err:
            await run.tool("github", args, {"error": str(err)}, "error")
            await run.fail(str(err))
            attempt = self._attempts.get(event.event_id, 0) + 1
            self._attempts[event.event_id] = attempt
            final = err.permanent or attempt >= MAX_ATTEMPTS
            if final or attempt == 1:  # recorded on the task once, and again when giving up
                plan = "It will not try again." if final else "It will keep trying."
                await self._comment(
                    sent.key,
                    f"Forge could not ask GitHub to review pull request #{sent.pr_number}: {err}. {plan}",
                    cid,
                )
            if final:
                log.error("giving up on the review of %s: %s", sent.key, err)
                return
            raise
        await run.tool("github", args, {"action": action})
        await run.succeed({"action": action})
        self._attempts.pop(event.event_id, None)
        log.info("%s: %s", sent.key, action)

    async def _comment(self, key: str, text: str, cid: str) -> None:
        request = pb.AddCommentRequest(task=key, body_md=text, visibility=pb.VISIBILITY_PUBLIC)
        try:
            await self.bot.call("AddComment", request, cid)
        except grpc.aio.AioRpcError as err:
            log.warning("could not comment on %s: %s", key, err.details())
