#!/usr/bin/env python3
# /// script
# requires-python = ">=3.10"
# dependencies = []
# ///
"""Opt-in local transport check. See docs/experimental-claude.md."""

import argparse
import json
import os
import shlex
import shutil
import subprocess
import tempfile
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path


def encode(data):
    return json.dumps(data, separators=(",", ":")).encode()


def messages(model, block, stop_reason="end_turn"):
    """A minimal streamed Messages response for one tool call or reply."""
    call = block["type"] == "tool_use"
    first = {**block, "input": {}} if call else {"type": "text", "text": ""}
    delta = (
        {"type": "input_json_delta", "partial_json": encode(block["input"]).decode()}
        if call
        else {"type": "text_delta", "text": block["text"]}
    )
    message = {
        "id": "msg_" + uuid.uuid4().hex,
        "type": "message",
        "role": "assistant",
        "model": model,
        "content": [],
        "stop_reason": None,
        "stop_sequence": None,
        "usage": {"input_tokens": 12, "output_tokens": 1},
    }
    frames = [
        {"type": "message_start", "message": message},
        {"type": "content_block_start", "index": 0, "content_block": first},
        {"type": "content_block_delta", "index": 0, "delta": delta},
        {"type": "content_block_stop", "index": 0},
        {
            "type": "message_delta",
            "delta": {
                "stop_reason": "tool_use" if call else stop_reason,
                "stop_sequence": None,
            },
            "usage": {"output_tokens": 7},
        },
        {"type": "message_stop"},
    ]
    return b"".join(
        b"event: " + frame["type"].encode() + b"\ndata: " + encode(frame) + b"\n\n"
        for frame in frames
    )


class Fixture(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def respond(self, status, data, kind="application/json"):
        self.send_response(status)
        self.send_header("Content-Type", kind)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_POST(self):
        path = self.path.partition("?")[0]
        if path == "/v1/messages/count_tokens":
            return self.respond(200, b'{"input_tokens":1}')
        if path != "/v1/messages":
            return self.respond(404, b"{}")
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        history = encode(request["messages"])
        if b"TEST_REJECT" in history:
            return self.respond(
                400,
                b'{"type":"error","error":{"type":"invalid_request_error","message":"fixture_rejection"}}',
            )
        if b"TEST_PAUSE" in history:
            partial = messages(
                request["model"], {"type": "text", "text": "PARTIAL"}, "pause_turn"
            )
            return self.respond(200, partial, "text/event-stream")
        if b"TEST_RESUME" in history:
            if b"TEST_FIRST" in history and b"TEST_SECOND" not in history:
                self.server.resumed.set()
            block = {"type": "text", "text": "RESUMED"}
        elif b"TEST_FIRST" in history:
            # Hold this request until the test has opened a second conversation
            # and redirected the first one through the real mux inbox.
            self.server.ready.set()
            self.server.resumed.wait(15)
            return
        elif b"TEST_SECOND" in history:
            block = {"type": "text", "text": "SECOND"}
        elif b"TEST_TOOLS" in history or b"TEST_LIMIT" in history:
            n = history.count(b'"type":"tool_result"')
            steps = [
                ("Read", {"file_path": "note.txt"}),
                (
                    "Edit",
                    {
                        "file_path": "note.txt",
                        "old_string": "before",
                        "new_string": "after",
                    },
                ),
                ("Bash", {"command": "printf fixture-sentinel"}),
            ]
            block = {"type": "text", "text": "DONE"}
            if n < len(steps):
                name, params = steps[n]
                block = {
                    "type": "tool_use",
                    "id": f"toolu_{n}",
                    "name": name,
                    "input": params,
                }
        else:
            return self.respond(400, b"{}")
        self.respond(200, messages(request["model"], block), "text/event-stream")


def verify(root, server, mux, claude, gaal):
    for name in ("home", "bin", "work", "tmp"):
        (root / name).mkdir(mode=0o700)
    launcher = root / "bin" / "claude"
    launcher.write_text(f"""#!/bin/sh
exec {shlex.quote(claude)} --bare --setting-sources user --tools Read,Edit,Bash --allowedTools 'Read,Edit,Bash(printf *)' "$@"
""")
    launcher.chmod(0o700)
    work = root / "work"
    (work / "note.txt").write_text("before\n")
    tmp = str(root / "tmp")
    env = {
        "PATH": f"{launcher.parent}:/usr/bin:/bin",
        "HOME": str(root / "home"),
        "TMPDIR": tmp,
        "CLAUDE_CODE_TMPDIR": tmp,
        "XDG_RUNTIME_DIR": tmp,
        "CLAUDE_CONFIG_DIR": str(root / "home" / ".claude"),
        "ANTHROPIC_BASE_URL": f"http://127.0.0.1:{server.server_port}",
        "ANTHROPIC_API_KEY": "loopback-fixture-only",
        "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
        "CLAUDE_CODE_DISABLE_SHELL_HEAD_START": "1",
        "DISABLE_AUTOUPDATER": "1",
        "HTTP_PROXY": "http://127.0.0.1:9",
        "HTTPS_PROXY": "http://127.0.0.1:9",
        "NO_PROXY": "127.0.0.1",
        "SHELL": "/bin/sh",
    }
    options = dict(
        cwd=work,
        env=env,
        stdin=subprocess.DEVNULL,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
    )
    dispatch = [
        mux,
        "--yes",
        "-E",
        "claude",
        "-m",
        "claude-sonnet-4-6",
        "--permission-mode",
        "acceptEdits",
        "--timeout",
        "20",
    ]

    def run(args):
        return json.loads(
            subprocess.run(args, timeout=30, check=True, **options).stdout
        )

    result = run(dispatch + ["TEST_TOOLS"])
    assert result["status"] == "completed" and result["response"] == "DONE"
    assert (work / "note.txt").read_text().strip() == "after"
    assert result["activity"]["files_changed"] == ["note.txt"]
    assert result["activity"]["commands_run"] == ["printf fixture-sentinel"]
    rejected = None
    for args, expected in [
        (["TEST_REJECT"], "provider_error"),
        (["TEST_PAUSE"], "result_error"),
        (["--max-turns", "1", "TEST_LIMIT"], "max_turns_reached"),
    ]:
        failed = run(dispatch + args)
        assert failed["status"] == "failed" and failed["error"]["code"] == expected
        assert not failed["response"]
        if expected == "provider_error":
            rejected = failed["metadata"]["session_id"]

    with subprocess.Popen(dispatch + ["TEST_FIRST"], **options) as worker:
        try:
            assert server.ready.wait(10), "first request did not start"
            records = (root / "home/.agent-mux/dispatches").glob("*/meta.json")
            active = next(p for p in records if not p.with_name("result.json").exists())
            # CLI output and the loopback request travel on different pipes.
            deadline = time.monotonic() + 5
            while not (meta := json.loads(active.read_bytes())).get("session_id"):
                if time.monotonic() > deadline:
                    raise TimeoutError("mux never recorded the first Claude session")
                time.sleep(0.02)
            other = run(
                [str(launcher), "-p", "--output-format", "json", "--", "TEST_SECOND"]
            )
            assert other["session_id"] != meta["session_id"]
            run([mux, "steer", meta["dispatch_id"], "redirect", "TEST_RESUME"])
            stdout, _ = worker.communicate(timeout=25)
            resumed = json.loads(stdout)
            assert server.resumed.is_set(), "redirect reached the wrong conversation"
            assert resumed["metadata"]["session_id"] == meta["session_id"]
            assert resumed["status"] == "completed" and resumed["response"] == "RESUMED"
        finally:
            if worker.poll() is None:
                worker.terminate()
                worker.wait(timeout=10)

    if gaal:
        env["GAAL_HOME"] = str(root / "gaal")
        assert run([gaal, "index", "backfill", "--engine", "claude"])["errors"] == 0
        tools = run([gaal, "inspect", result["metadata"]["session_id"][:8]])
        assert tools["turns"] == 1 and tools["command_count"] == 1
        assert tools["file_count"]["edited"] == 1
        assert run([gaal, "inspect", rejected[:8]])["error_count"] == 1
        transcript = subprocess.run(
            [gaal, "transcript", meta["session_id"][:8], "--stdout"],
            timeout=20,
            check=True,
            **options,
        ).stdout
        assert (
            b"TEST_FIRST" in transcript
            and b"RESUMED" in transcript
            and b"TEST_SECOND" not in transcript
        )
        print("PASS: Gaal reads the tool, failure and resumed Claude transcripts")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mux", "--agent-mux", required=True)
    parser.add_argument("--gaal")
    parser.add_argument("--claude", required=True)
    args = parser.parse_args()
    mux, cli = shutil.which(args.mux), shutil.which(args.claude)
    gaal = shutil.which(args.gaal) if args.gaal else None
    if not mux or not cli or (args.gaal and not gaal) or os.name != "posix":
        print("SKIP: select installed executables on a POSIX host")
        return
    if not __debug__:
        raise RuntimeError("Run without Python optimization to enable checks")
    with (
        tempfile.TemporaryDirectory() as temp,
        ThreadingHTTPServer(("127.0.0.1", 0), Fixture) as server,
    ):
        server.ready, server.resumed = threading.Event(), threading.Event()
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            verify(
                Path(temp).resolve(),
                server,
                str(Path(mux).absolute()),
                str(Path(cli).absolute()),
                str(Path(gaal).absolute()) if gaal else None,
            )
        finally:
            server.shutdown()
    print(
        "PASS: local Claude CLI tool activity, provider rejection, turn limit and directed resume"
    )


if __name__ == "__main__":
    main()
