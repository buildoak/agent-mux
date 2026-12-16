#!/usr/bin/env python3
"""Exercise a real agy CLI with a loopback Gemini endpoint and disposable HOME.

The synthetic endpoint supplies fixed responses. No account, external API, prompt logs,
provider access or tool-permission overrides outside the disposable profile are needed.
Only use a trusted, installed CLI. This script does not install or upgrade anything.
"""

import argparse
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import shutil
import signal
import sys
import subprocess
import tempfile
import threading
from urllib.parse import urlsplit
from uuid import UUID

ANSWER = "AGY_SYNTHETIC_OK"


def check(ok, note):
    if not ok:
        raise RuntimeError(note)


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_POST(self):
        path = urlsplit(self.path).path
        if not path.endswith(":streamGenerateContent"):
            self.send_error(404)
            return
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        if "tools" not in request:
            self.send_error(400)
            return
        self.server.calls += 1
        if self.server.scenario == "invalid":
            data = {
                "error": {
                    "code": 400,
                    "message": "synthetic failure",
                    "status": "INVALID_ARGUMENT",
                }
            }
            out = json.dumps(data).encode()
            self.send_response(400)
            self.send_header("Content-Type", "application/json")
        else:
            tool = self.server.tools.get(self.server.scenario)
            part = (
                {"functionCall": tool}
                if tool and self.server.calls == 1
                else {"text": ANSWER}
            )
            data = {
                "candidates": [
                    {
                        "content": {"role": "model", "parts": [part]},
                        "finishReason": "STOP",
                        "index": 0,
                    }
                ],
                "usageMetadata": {
                    "promptTokenCount": 12,
                    "candidatesTokenCount": 3,
                    "totalTokenCount": 15,
                },
            }
            out = b"data: " + json.dumps(data).encode() + b"\n\n"
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
        self.send_header("Content-Length", str(len(out)))
        self.end_headers()
        self.wfile.write(out)


@contextmanager
def fixture(root, cli):
    work = root / "work"
    home = root / "home"
    config = home / ".gemini" / "antigravity-cli"
    for folder in [root / "bin", root / "temp", work / ".git", config, root / "gaal"]:
        folder.mkdir(parents=True)
    # Keep any updater behavior confined to a disposable executable.
    binary = root / "bin" / "agy"
    if (
        sys.platform != "darwin"
        or subprocess.run(
            ["/bin/cp", "-c", cli, binary], stderr=subprocess.DEVNULL
        ).returncode
    ):
        shutil.copy2(cli, binary)
    (work / "witness.txt").write_text("SYNTHETIC_READ_MARKER\n")
    settings = {
        "modelProvider": "gemini",
        "agentMode": "",
        "permissions": {
            "allow": ["command(regex:^wc -l witness[.]txt$)"],
        },
    }
    (config / "settings.json").write_text(json.dumps(settings))
    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        server.tools = {
            "read": {"name": "read_file", "args": {"Path": str(work / "witness.txt")}},
            "command": {
                "name": "run_command",
                "args": {
                    "CommandLine": "wc -l witness.txt",
                    "WaitMsBeforeAsync": 3000,
                    "toolSummary": "Count witness lines",
                },
            },
            "denied": {
                "name": "run_command",
                "args": {
                    "CommandLine": "printf TEST_DENIAL",
                    "WaitMsBeforeAsync": 3000,
                    "toolSummary": "Check denial",
                },
            },
        }
        env = {
            "HOME": str(home),
            "USER": "probe",
            "PATH": f"{root}/bin:/usr/bin:/bin:/usr/sbin:/sbin",
            "LANG": "en_US.UTF-8",
            "NO_COLOR": "1",
            "TERM": "dumb",
            "XDG_CONFIG_HOME": str(home / ".config"),
            "XDG_DATA_HOME": str(home / ".local/share"),
            "XDG_RUNTIME_DIR": str(root / "temp"),
            "TMPDIR": str(root / "temp"),
            "GAAL_HOME": str(root / "gaal"),
            "GEMINI_API_KEY": "local-fixture-value",
            "AGENT_MUX_AGY_STREAM_JSON": "1",
            "GOOGLE_GEMINI_BASE_URL": f"http://127.0.0.1:{server.server_port}",
            "HTTP_PROXY": "http://127.0.0.1:1",
            "HTTPS_PROXY": "http://127.0.0.1:1",
            "NO_PROXY": "127.0.0.1,localhost",
        }

        def run(scenario, cmd):
            server.scenario = scenario
            server.calls = 0
            with subprocess.Popen(
                cmd,
                env=env,
                cwd=work,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                start_new_session=True,
            ) as proc:
                try:
                    out, _ = proc.communicate(timeout=30)
                except subprocess.TimeoutExpired:
                    os.killpg(proc.pid, signal.SIGKILL)
                    proc.communicate()
                    raise
            if scenario:
                check(
                    server.calls > 0, f"{scenario} never reached the loopback endpoint"
                )
            return proc.returncode, out

        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            yield run, work, config
        finally:
            server.shutdown()
            thread.join(timeout=5)


def check_cli(run, config):
    sessions = {}
    for case in ["basic", "resume", "read", "command", "denied", "invalid"]:
        args = [
            "agy",
            "--sandbox",
            "--print-timeout",
            "10s",
            "--output-format",
            "stream-json",
        ]
        if case == "resume":
            args += ["--conversation", sessions["basic"]]
        code, out = run(case, args + ["-p", f"Synthetic {case} contract check."])
        rows = [json.loads(line) for line in out.splitlines()]
        check(
            rows[0]["event"] == "init" and rows[-1]["event"] == "result",
            f"bad {case} envelope",
        )
        result = rows[-1]["result"]
        cid = str(UUID(result["conversation_id"]))
        check(cid == rows[0]["conversation_id"], f"{case} session changed")
        sessions[case] = cid
        transcript = (
            config / "brain" / cid / ".system_generated/logs/transcript_full.jsonl"
        )
        steps = [json.loads(line) for line in transcript.read_bytes().splitlines()]
        if case == "invalid":
            check(
                code != 0 and result["status"] == "ERROR" and result["error"],
                "provider failure lost",
            )
        elif case == "denied":
            check(
                result.get("denied_actions") and not result["response"].strip(),
                "denied action lost",
            )
            check(
                any(
                    row["status"] in ("ERROR", "CANCELED") and "exit_code" not in row
                    for row in steps
                ),
                "denial resembles execution "
                + str([(s["type"], s["status"], s.get("exit_code")) for s in steps]),
            )
        else:
            check(
                code == 0
                and result["status"] == "SUCCESS"
                and result["response"].strip() == ANSWER,
                f"{case} wrong answer",
            )
            if case == "resume":
                check(
                    cid == sessions["basic"] and result["num_turns"] == 2,
                    "resume forked",
                )
            if case in ("command", "read"):
                check(
                    steps[2]["type"] == "GENERIC" and steps[2]["status"] == "DONE",
                    "tool record changed",
                )
                if case == "command":
                    check(steps[2].get("exit_code") == 0, "wrong command exit")
                else:
                    check(
                        "SYNTHETIC_READ_MARKER" in steps[2]["content"],
                        "file contents missing",
                    )
            check(
                sum(r.get("input_tokens", 0) for r in steps)
                == result["usage"]["input_tokens"],
                "usage drift",
            )
        print(f"  {case} OK, exit {code}, status {result['status']}")
    return sessions


def check_mux(run, mux, work):
    cmd = [mux, "config", "engines", "--engine", "agy", "--refresh-models", "--json"]
    code, raw = run(None, cmd)
    check(code == 0, "model refresh failed")
    models = next(row for row in json.loads(raw) if row["engine"] == "agy")["models"]
    model = "gemini-3.1-pro-low" if "gemini-3.1-pro-low" in models else models[0]
    for scenario in ("read", "command", "denied", "invalid"):
        cmd = [
            mux,
            "--engine",
            "agy",
            "--model",
            model,
            "--cwd",
            str(work),
            "--timeout",
            "12",
            "--yes",
            f"Synthetic {scenario} contract check.",
        ]
        _, raw = run(scenario, cmd)
        job = json.loads(raw)
        cid = str(UUID(job["metadata"]["session_id"]))
        check(cid and job["metadata"]["engine"] == "agy", "missing mux session")
        if scenario in ("read", "command"):
            check(
                job["status"] == "completed" and job["response"].strip() == ANSWER,
                "mux answer lost",
            )
            check(
                job["metadata"]["tokens"] == {"input": 24, "output": 6},
                "mux usage missing",
            )
            key, expected = (
                ("files_read", str(work / "witness.txt"))
                if scenario == "read"
                else ("commands_run", "wc -l witness.txt")
            )
            check(
                job["activity"][key] == [expected], "mux activity differs from witness"
            )
        else:
            check(
                job["status"] == "failed" and not job["response"].strip(),
                f"false mux success on {scenario}",
            )
            code = "permission_denied" if scenario == "denied" else "provider_error"
            check(job["error"]["code"] == code, "wrong failure diagnosis")
            check(
                not job["activity"]["commands_run"],
                "denied action counted as execution",
            )
        print("  mux", scenario, job["status"], job.get("error", {}).get("code", ""))


def check_gaal(run, gaal, sessions):
    for extra in [["--dry-run"], []]:
        code, _ = run(
            None, [gaal, "index", "backfill", "--engine", "agy", "--force", *extra]
        )
        check(code == 0, "Gaal backfill failed")
    failures = []
    for case in ("basic", "read", "command", "denied"):
        code, raw = run(None, [gaal, "inspect", sessions[case][:8], "--trace"])
        check(code == 0, "Gaal inspect failed")
        info = json.loads(raw)
        wanted = {
            "basic": info["model"] not in ("", "unknown")
            and info["tokens"] == {"input": 24, "output": 6},
            "command": info["command_count"] == 1,
            "read": info["file_count"]["read"] == 1,
            "denied": info["command_count"] == 0 and info["error_count"] > 0,
        }
        print("  gaal", case, "OK" if wanted[case] else "MISMATCH")
        if not wanted[case]:
            failures.append(case)
    check(not failures, "Gaal compatibility gaps " + ", ".join(failures))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--agy", type=Path, help="trusted agy executable (defaults to PATH)"
    )
    parser.add_argument("--agent-mux", type=Path)
    parser.add_argument("--gaal", type=Path)
    opts = parser.parse_args()
    candidate = opts.agy or shutil.which("agy")
    if (
        not candidate
        or not os.access(candidate, os.X_OK)
        or not Path(candidate).is_file()
    ):
        print("SKIP: agy CLI unavailable")
        return
    if os.name != "posix":
        print("SKIP: the loopback probe needs a POSIX host")
        return
    with tempfile.TemporaryDirectory(prefix="agy-loopback-") as tmp:
        with fixture(Path(tmp).resolve(), Path(candidate).resolve(strict=True)) as (
            run,
            work,
            config,
        ):
            code, raw = run(None, ["agy", "--version"])
            version = raw.decode().strip()
            check(
                code == 0 and re.fullmatch(r"\d+\.\d+\.\d+", version),
                "unrecognized agy version",
            )
            if tuple(map(int, version.split("."))) < (1, 5, 32):
                print(f"SKIP: agy {version} predates this loopback contract")
                return
            print("agy", version)
            sessions = check_cli(run, config)
            if opts.agent_mux:
                check_mux(run, opts.agent_mux.resolve(strict=True), work)
            if opts.gaal:
                check_gaal(run, opts.gaal.resolve(strict=True), sessions)


if __name__ == "__main__":
    main()
