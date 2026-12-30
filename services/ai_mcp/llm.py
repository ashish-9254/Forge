"""A small client for any OpenAI-compatible chat endpoint. The provider is only configuration."""

import asyncio
import logging

import httpx

log = logging.getLogger("ai_mcp")

TIMEOUT_SECONDS = 60
RETRY_DELAYS = (5, 20, 60)  # free tiers answer 429 often
MAX_WAIT_SECONDS = 60


class LLMError(Exception):
    pass


class LLM:
    def __init__(self, base_url: str, api_key: str, model: str, delays=RETRY_DELAYS, transport=None):
        self._url = base_url.rstrip("/") + "/chat/completions"
        self._headers = {"Authorization": f"Bearer {api_key}"} if api_key else {}
        self._delays = delays
        self._transport = transport  # tests replace the network
        self.model = model

    async def ask(self, system: str, user: str) -> str:
        messages = [{"role": "system", "content": system}, {"role": "user", "content": user}]
        body = {"model": self.model, "messages": messages}
        async with httpx.AsyncClient(timeout=TIMEOUT_SECONDS, transport=self._transport) as client:
            for delay in (*self._delays, None):
                try:
                    reply = await client.post(self._url, json=body, headers=self._headers)
                except httpx.TransportError as err:
                    problem, wait = f"cannot reach the model: {type(err).__name__}", delay
                else:
                    if reply.status_code == 200:
                        return _text(reply)
                    problem = f"the model answered {reply.status_code}: {reply.text[:300]}"
                    if reply.status_code != 429 and reply.status_code < 500:
                        raise LLMError(problem)  # a wrong key or model will not fix itself
                    wait = _retry_after(reply, delay)
                if delay is None:
                    raise LLMError(problem)
                log.warning("%s; trying again in %ss", problem[:120], wait)
                await asyncio.sleep(wait)


def _retry_after(reply: httpx.Response, delay):
    asked = reply.headers.get("retry-after", "")
    if delay is None or not asked.isdigit():
        return delay
    return min(int(asked), MAX_WAIT_SECONDS)


def _text(reply: httpx.Response) -> str:
    try:
        content = reply.json()["choices"][0]["message"]["content"]
    except (ValueError, KeyError, IndexError, TypeError):
        content = None
    if not content:
        raise LLMError("the model sent no text")
    return content
