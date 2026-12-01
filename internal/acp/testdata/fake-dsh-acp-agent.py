#!/usr/bin/env python3
"""Minimal ACP v1 stdio agent used by official DSH contract tests."""
import json
import sys

def write(msg):
    sys.stdout.write(json.dumps(msg, separators=(",", ":")) + "\n")
    sys.stdout.flush()

session_id = "acp-contract-1"
pending = None

for line in sys.stdin:
    line = line.strip()
    if not line:
        continue
    try:
        msg = json.loads(line)
    except json.JSONDecodeError:
        continue
    method = msg.get("method") or ""
    params = msg.get("params") or {}
    req_id = msg.get("id")

    def respond(result):
        write({"jsonrpc": "2.0", "id": req_id, "result": result})

    if method == "initialize":
        respond({
            "protocolVersion": 1,
            "agentInfo": {"name": "fake-dsh-acp-agent"},
            "agentCapabilities": {"loadSession": False},
        })
    elif method == "session/new":
        respond({"sessionId": session_id, "configOptions": []})
    elif method == "session/prompt":
        prompt = params.get("prompt") or []
        text = ""
        if prompt and isinstance(prompt[0], dict):
            text = str(prompt[0].get("text") or "")
        write({
            "jsonrpc": "2.0",
            "method": "session/update",
            "params": {
                "sessionId": session_id,
                "update": {
                    "sessionUpdate": "agent_message_chunk",
                    "content": {"type": "text", "text": "fake-acp:" + text},
                },
            },
        })
        respond({"stopReason": "end_turn"})
    elif method == "session/cancel":
        if pending is not None:
            write({"jsonrpc": "2.0", "id": pending, "result": {"stopReason": "cancelled"}})
            pending = None
    elif method == "session/close":
        respond({})
    elif method == "session/set_config_option":
        respond({"configOptions": []})
