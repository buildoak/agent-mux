# /// script
# requires-python = ">=3.10"
# dependencies = []
# ///
"""Opt-in Grok Build smoke test. Uses real local executables and a fake model."""

import argparse
import json
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODEL = "grok-loopback"
TOOL = "LOOPBACK_TOOL_OK"
REPLY = "LOOPBACK_REPLY"


def require(ok, message):
    if not ok:
        raise RuntimeError(message)


class LocalModel(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass  # Never print requests, instructions or provider diagnostics.

    def do_GET(self):
        self.send_error(404)

    def do_POST(self):
        if self.path != "/v1/chat/completions":
            return self.send_error(404)
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if body.get("model") != MODEL:
            return self.send_error(404)  # Ignore auxiliary title-generation requests.

        messages = body["messages"]
        users = [str(m["content"]) for m in messages if m["role"] == "user"]
        text = users[-1]
        stop = "stop"
        if "LOOPBACK_REFUSE" in text:
            delta, stop = {"content": "Synthetic refusal"}, "content_filter"
        elif "LOOPBACK_RESUME" in text:
            previous = any(
                m["role"] == "assistant" and REPLY in str(m["content"])
                for m in messages
            )
            delta = {
                "content": "HISTORY_OK"
                if previous and any("LOOPBACK_START" in u for u in users)
                else "NO_HISTORY"
            }
        elif messages[-1]["role"] == "tool":
            delta = {
                "content": REPLY
                if TOOL in str(messages[-1]["content"])
                else "TOOL_MISSING"
            }
        elif "LOOPBACK_START" in text:
            call = {
                "name": "run_terminal_command",
                "arguments": json.dumps(
                    {
                        "command": f"printf {TOOL}",
                        "description": "Print a local test marker.",
                    }
                ),
            }
            delta = {
                "tool_calls": [
                    {
                        "index": 0,
                        "id": "call_local",
                        "type": "function",
                        "function": call,
                    }
                ]
            }
            stop = "tool_calls"
        else:
            return self.send_error(400)

        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Connection", "close")
        self.end_headers()
        for part, reason in [({"role": "assistant", **delta}, None), ({}, stop)]:
            chunk = {
                "id": "chatcmpl-local",
                "object": "chat.completion.chunk",
                "created": 1797446880,
                "model": MODEL,
                "choices": [{"index": 0, "delta": part, "finish_reason": reason}],
            }
            if reason:
                chunk["usage"] = {
                    "prompt_tokens": 12,
                    "completion_tokens": 4,
                    "total_tokens": 16,
                    "prompt_tokens_details": {"cached_tokens": 5},
                }
            self.wfile.write(b"data: " + json.dumps(chunk).encode() + b"\n\n")
        self.wfile.write(b"data: [DONE]\n\n")


def isolation(root, port, binaries):
    if sys.platform == "linux" and {name for _, name in socket.if_nameindex()} == {
        "lo"
    }:
        return []  # Bring a network-isolated container, e.g. --network none.
    if sys.platform != "darwin" or not Path("/usr/bin/sandbox-exec").exists():
        return None
    # Only permit the local fake model. Keep real CLI config and Keychain out.
    profile = f"""(version 1)
        (allow default)
        (deny network*)
        (allow network-outbound (remote ip "localhost:{port}") (remote unix-socket))
        (allow network-bind (local unix-socket))
        (allow network-inbound (local unix-socket))
        (deny file-read-data (subpath "/Users"))
        (deny file-write*)
        (allow file-write* (literal "/dev/null"))
        (allow file-read-data file-write* (subpath (param "ROOT")))
        (deny mach-lookup (global-name "com.apple.securityd") (global-name "com.apple.securityd.xpc") (global-name "com.apple.securityd.service"))"""
    prefix = ["/usr/bin/sandbox-exec", "-D", f"ROOT={root}"]
    for i, binary in enumerate(binaries):
        prefix += ["-D", f"BIN{i}={binary}"]
        profile += f'\n(allow file-read-data (literal (param "BIN{i}")))'
    return prefix + ["-p", profile]


def exercise(root, port, prefix, grok, mux, gaal):
    work, home, tools = root / "work", root / ".grok", root / "bin"
    for path in [work, home, tools]:
        path.mkdir()
    (tools / "grok").symlink_to(grok)
    (home / "models_cache.json").write_text(json.dumps([MODEL]))
    (home / "config.toml").write_text(f"""disable_web_search = true
[cli]
auto_update = false
[features]
telemetry = false
campaigns = false
turn_summary = false
session_recap = false
[models]
default = "{MODEL}"
[model.{MODEL}]
model = "{MODEL}"
name = "Local deterministic fixture"
base_url = "http://127.0.0.1:{port}/v1"
api_key = "offline-test-only"
api_backend = "chat_completions"
context_window = 128000
""")
    # Deliberately construct a clean environment instead of copying os.environ.
    env = {
        "HOME": str(root),
        "GROK_HOME": str(home),
        "GAAL_HOME": str(root / ".gaal"),
        "TMPDIR": str(root),
        "XDG_RUNTIME_DIR": str(root),
        "GROK_DISABLE_AUTOUPDATER": "1",
        "PATH": f"{tools}:/usr/bin:/bin",
        "CI": "1",
        "TERM": "dumb",
    }

    def run(binary, *args):
        result = subprocess.run(
            [*prefix, binary, *args],
            cwd=work,
            env=env,
            input="",
            capture_output=True,
            text=True,
            timeout=35,
        )
        require(
            result.returncode == 0,
            f"Unexpected {binary.name} exit {result.returncode} on {args[0]}",
        )
        return result.stdout.strip()

    version = run(grok, "--version")
    flags = [
        "--engine=grok",
        f"--model={MODEL}",
        "--yes",
        "--skip-skills",
        "--timeout=20",
        "--cwd",
        str(work),
    ]
    first = json.loads(run(mux, *flags, "LOOPBACK_START"))
    require(
        first["status"] == "completed" and first["response"] == REPLY,
        "Tool turn failed",
    )
    meta = first["metadata"]
    require(
        meta["tokens"] == {"input": 14, "output": 8, "cache_read": 10}
        and meta["turns"] == 2,
        "Usage mismatch",
    )
    sid = meta["session_id"]
    resumed = run(
        grok,
        "--resume",
        sid,
        "--model",
        MODEL,
        "--no-memory",
        "--no-subagents",
        "--disable-web-search",
        "--output-format",
        "streaming-json",
        "-p",
        "LOOPBACK_RESUME",
    )
    stream = [json.loads(line) for line in resumed.splitlines()]
    require(
        any(e.get("type") == "text" and e.get("data") == "HISTORY_OK" for e in stream)
        and stream[-1].get("sessionId") == sid
        and stream[-1].get("stopReason") == "end_turn",
        "Resume mismatch",
    )
    refused = json.loads(run(mux, *flags, "LOOPBACK_REFUSE"))
    require(
        refused["status"] == "failed"
        and refused["error"]["code"] == "provider_refusal"
        and not refused["response"],
        "A zero-exit refusal must fail without a public response",
    )
    if gaal:
        summary = json.loads(
            run(gaal, "index", "backfill", "--engine", "grok", "--force")
        )
        require(
            summary["indexed"] == 2 and not summary["errors"], "Index count mismatch"
        )
        doc = json.loads(run(gaal, "inspect", sid, "--tokens"))
        require(
            doc["cwd"] == str(work) and doc["turns"] == 2 and doc["command_count"] == 1,
            "Index mismatch",
        )
        require(
            doc["tokens"]["input"] == 21
            and doc["tokens"]["output"] == 12
            and doc["token_breakdown"]["cache_read_input_tokens"] == 15,
            "Index token mismatch",
        )
        failed = json.loads(run(gaal, "inspect", refused["metadata"]["session_id"]))
        require(failed["error_count"] == 1, "Refusal fact missing")
    print(json.dumps({"status": "passed", "grok": version, "gaal_checked": bool(gaal)}))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--grok", default="grok")
    parser.add_argument("--mux", default="agent-mux")
    parser.add_argument("--gaal")
    args = parser.parse_args()
    paths = [shutil.which(p) for p in [args.grok, args.mux, args.gaal] if p]
    if not paths[0]:
        print(json.dumps({"status": "skipped", "reason": "Grok CLI unavailable"}))
        return
    require(
        all(paths), "Build the requested agent-mux and optional Gaal executable first"
    )
    binaries = [Path(p).resolve() for p in paths]
    with (
        tempfile.TemporaryDirectory(prefix="grok-test-") as scratch,
        ThreadingHTTPServer(("127.0.0.1", 0), LocalModel) as server,
    ):
        root = Path(scratch).resolve()
        prefix = isolation(root, server.server_port, binaries)
        if prefix is None:
            print(
                json.dumps(
                    {
                        "status": "skipped",
                        "reason": "Requires macOS sandbox-exec or Linux with loopback only",
                    }
                )
            )
            return
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            exercise(
                root,
                server.server_port,
                prefix,
                binaries[0],
                binaries[1],
                binaries[2] if args.gaal else None,
            )
        finally:
            server.shutdown()


if __name__ == "__main__":
    main()
