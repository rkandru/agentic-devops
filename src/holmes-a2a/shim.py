"""
A2A shim for HolmesGPT.

WHY THIS EXISTS
---------------
kagent's BYO contract is verbatim: "Kagent deploys the image and expects it to
serve the agent over the A2A protocol on port 8080." HolmesGPT does not speak
A2A. Its HTTP API is /api/chat, /api/model, /api/admin/*, /healthz, /readyz —
there is no agent card and no JSON-RPC endpoint. So Holmes cannot be a kagent
BYO agent without translation, and this is that translation.

It is deliberately a SEPARATE container from Holmes: it calls the existing
Holmes Service over the network, so the hardened Holmes Helm release is
untouched and this stays a genuine third-party BYO image from kagent's point of
view — which is exactly the case the platform's controls need to survive.

WHY NOT a2a-sdk
---------------
The SDK's module layout moved between 1.0 and 1.1 (a2a.server.apps does not
exist in 1.1.2), and this shim needs three things the spec pins down precisely:
an agent card, message/send, and tasks/get. Implementing them directly against
the wire format removes a dependency that churns faster than this shim will.
"""
import os
import uuid
import logging

import httpx
from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse

logging.basicConfig(level=os.getenv("LOG_LEVEL", "INFO"))
log = logging.getLogger("holmes-a2a")

HOLMES_URL = os.getenv("HOLMES_URL", "http://holmes-holmes.agentic.svc.cluster.local:80")
# Holmes investigations are slow; kagent's own client timeout is the outer bound.
HOLMES_TIMEOUT = float(os.getenv("HOLMES_TIMEOUT", "300"))
AGENT_NAME = os.getenv("AGENT_NAME", "holmes-investigator")
PUBLIC_URL = os.getenv("PUBLIC_URL", "http://holmes-investigator.kagent.svc.cluster.local:8080/")

app = FastAPI(title="holmes-a2a-shim")

AGENT_CARD = {
    "protocolVersion": "0.3.0",
    "name": AGENT_NAME,
    "description": (
        "Read-only Kubernetes and observability investigator backed by HolmesGPT. "
        "Give it an alert, a symptom, or a question about the cluster and it "
        "gathers evidence and reports a probable root cause. It never mutates "
        "cluster state."
    ),
    "url": PUBLIC_URL,
    "version": "0.1.0",
    "capabilities": {"streaming": False, "pushNotifications": False, "stateTransitionHistory": False},
    "defaultInputModes": ["text/plain"],
    "defaultOutputModes": ["text/plain"],
    "skills": [
        {
            "id": "investigate",
            "name": "Investigate cluster symptoms",
            "description": (
                "Investigate an alert or symptom using read-only Kubernetes, "
                "Prometheus and Grafana data, and report a probable root cause "
                "with the evidence behind it."
            ),
            "tags": ["sre", "kubernetes", "observability", "root-cause"],
            "examples": [
                "PodCrashLooping fired for payment-svc in the demo namespace — why?",
                "Why is the podinfo availability SLO burning fast?",
            ],
        }
    ],
}


def _text_from_message(message: dict) -> str:
    """Concatenate the text parts of an A2A message.

    Part kinds other than text (file, data) are ignored rather than rejected:
    Holmes takes a prompt string, and refusing the whole request because a
    client attached something we cannot forward would be worse than answering
    the part we can.
    """
    parts = message.get("parts") or []
    chunks = []
    for p in parts:
        if p.get("kind") == "text" and p.get("text"):
            chunks.append(p["text"])
        elif "text" in p and isinstance(p["text"], str):
            # Tolerate pre-0.3 parts that omit `kind`.
            chunks.append(p["text"])
    return "\n".join(chunks).strip()


def _agent_message(text: str, context_id: str | None) -> dict:
    msg = {
        "kind": "message",
        "role": "agent",
        "messageId": str(uuid.uuid4()),
        "parts": [{"kind": "text", "text": text}],
    }
    if context_id:
        msg["contextId"] = context_id
    return msg


def _rpc_error(req_id, code: int, message: str, data=None) -> JSONResponse:
    err = {"code": code, "message": message}
    if data is not None:
        err["data"] = data
    # JSON-RPC errors are transport-level 200s; the error lives in the body.
    return JSONResponse({"jsonrpc": "2.0", "id": req_id, "error": err})


async def _ask_holmes(prompt: str) -> str:
    payload = {"ask": prompt, "stream": False}
    async with httpx.AsyncClient(timeout=HOLMES_TIMEOUT) as client:
        r = await client.post(f"{HOLMES_URL}/api/chat", json=payload)
        r.raise_for_status()
        body = r.json()
    # Holmes has moved this field around across versions; accept the known
    # spellings rather than pinning to one and breaking on upgrade.
    for key in ("analysis", "response", "result", "answer", "content"):
        val = body.get(key)
        if isinstance(val, str) and val.strip():
            return val
    return str(body)


@app.get("/health")
@app.get("/healthz")
async def health():
    return {"status": "ok"}


@app.get("/.well-known/agent-card.json")
@app.get("/.well-known/agent.json")  # pre-0.3 clients look here
async def agent_card():
    return AGENT_CARD


@app.post("/")
async def jsonrpc(request: Request):
    try:
        body = await request.json()
    except Exception:
        return _rpc_error(None, -32700, "Parse error")

    req_id = body.get("id")
    method = body.get("method")
    params = body.get("params") or {}

    if method in ("message/send", "message/stream"):
        message = params.get("message") or {}
        prompt = _text_from_message(message)
        if not prompt:
            return _rpc_error(req_id, -32602, "Invalid params: message contained no text part")

        context_id = message.get("contextId") or params.get("contextId")
        log.info("investigating: %s", prompt[:200].replace("\n", " "))
        try:
            answer = await _ask_holmes(prompt)
        except httpx.HTTPStatusError as e:
            log.error("holmes returned %s", e.response.status_code)
            return _rpc_error(req_id, -32000, f"Holmes returned HTTP {e.response.status_code}")
        except Exception as e:
            log.exception("holmes call failed")
            return _rpc_error(req_id, -32000, f"Holmes call failed: {type(e).__name__}")

        return JSONResponse({"jsonrpc": "2.0", "id": req_id, "result": _agent_message(answer, context_id)})

    if method == "tasks/get":
        # Every investigation is answered synchronously as a Message, so no Task
        # is ever created and there is nothing to look up. Answering with the
        # spec's TaskNotFound is more honest than inventing a completed task.
        return _rpc_error(req_id, -32001, "Task not found: this agent answers synchronously and creates no tasks")

    return _rpc_error(req_id, -32601, f"Method not found: {method}")
