"""An agent acting as its own bot member: its token, its Tracker calls and its run log."""

import logging
import time
from functools import cached_property

import grpc

from backend import TIMEOUT_SECONDS, Backend
from stubs import tracker_pb2 as pb, tracker_pb2_grpc

log = logging.getLogger("ai_mcp")

REFRESH_BEFORE_SECONDS = 60


class Bot:
    def __init__(self, backend: Backend, tracker_addr: str, token: str):
        self._backend = backend
        self._tracker_addr = tracker_addr
        self._pat = token
        self._access_token = ""
        self._expires_at = 0

    @cached_property
    def _tracker(self):
        channel = grpc.aio.insecure_channel(self._tracker_addr)
        return tracker_pb2_grpc.TrackerServiceStub(channel)

    async def metadata(self, correlation_id: str) -> tuple:
        """What goes with every call the bot makes: its token and the correlation id."""
        if time.time() > self._expires_at - REFRESH_BEFORE_SECONDS:
            claims = await self._backend.exchange(self._pat, correlation_id)
            self._access_token = claims.access_token
            self._expires_at = claims.access_expires_at.seconds
        return (
            ("authorization", f"Bearer {self._access_token}"),
            ("x-correlation-id", correlation_id),
        )

    async def call(self, method: str, request, correlation_id: str):
        """Calls Tracker as the bot. Raises grpc.aio.AioRpcError."""
        metadata = await self.metadata(correlation_id)
        return await getattr(self._tracker, method)(
            request, metadata=metadata, timeout=TIMEOUT_SECONDS
        )

    async def start_run(
        self,
        agent: int,
        trigger: str,
        inputs: dict,
        correlation_id: str,
        task: str = "",
        project: str = "",
    ) -> "Run":
        request = pb.StartAgentRunRequest(agent=agent, task=task, project=project, trigger=trigger)
        request.input.update(inputs)
        run = await self.call("StartAgentRun", request, correlation_id)
        return Run(self, run.id, correlation_id)


class Run:
    """One logged run. Logging is best effort: a failure here never fails the agent's work."""

    def __init__(self, bot: Bot, run_id: str, correlation_id: str):
        self.bot = bot
        self.id = run_id
        self.correlation_id = correlation_id

    async def tool(self, name: str, args: dict, result: dict, status: str = "ok") -> None:
        request = pb.RecordToolCallRequest(run_id=self.id, tool=name, status=status)
        request.args.update(args)
        request.result.update(result)
        await self._log("RecordToolCall", request)

    async def succeed(self, output: dict) -> None:
        request = pb.FinishAgentRunRequest(run_id=self.id, status=pb.RUN_STATUS_SUCCEEDED)
        request.output.update(output)
        await self._log("FinishAgentRun", request)

    async def fail(self, error: str) -> None:
        request = pb.FinishAgentRunRequest(
            run_id=self.id, status=pb.RUN_STATUS_FAILED, error=error[:2000]
        )
        await self._log("FinishAgentRun", request)

    async def _log(self, method: str, request) -> None:
        try:
            await self.bot.call(method, request, self.correlation_id)
        except grpc.aio.AioRpcError as err:
            log.warning("%s for run %s failed: %s %s", method, self.id, err.code(), err.details())
