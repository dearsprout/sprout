"""Run the compiled Sprout daemon with SQLite and a local model fixture."""
import argparse
import contextlib
import datetime
import http.server
import json
import os
import re
import signal
import subprocess
import threading
import time
import urllib.error
import urllib.request
from pathlib import Path

from qa_environment import isolated_instance, work_snapshot, configure_model


def latest_history(messages):
    # The dynamic clock and capability list follow the cacheable transcript.
    tail = messages[-1]
    if tail.get("role") == "user" and str(tail.get("content", "")).startswith(("用户时区未知", "用户当地时间 ", "当前 UTC 时间：")):
        return messages[-2]
    return tail


class Model(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.0"

    def log_message(self, *args):
        pass

    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        message = latest_history(body["messages"])
        latest = message.get("content", "")
        if latest == "BROWSER_CRASH_FIXTURE":
            self.send_json({"choices": [{"message": {
                "role": "assistant",
                "tool_calls": [{
                    "id": "browser-crash-open",
                    "type": "function",
                    "function": {"name": "browser_open", "arguments": json.dumps({"url": self.server.browser_url})},
                }],
            }}]})
            return
        if message.get("tool_call_id") == "browser-crash-open":
            result = json.loads(latest)
            reply = "browser fixture opened" if result.get("run", {}).get("status") == "ready" else "browser fixture failed"
            self.send_json({"choices": [{"message": {"role": "assistant", "content": reply}}]})
            return
        if "RESEARCH" in latest:
            scheduled = "SCHEDULED" in latest
            if scheduled:
                tools = sorted(tool["function"]["name"] for tool in body.get("tools", []))
                expected = ["alarm__cancel", "alarm__create", "alarm__list", "connector__list_commands",
                            "connector__invoke", "connector__search", "voice__call_user"]
                if "定时跟进执行" not in body["messages"][0]["content"] or tools != expected:
                    self.send_error(400)
                    return
            deliver = "UNCHANGED" not in latest
            answer = json.dumps({
                "deliver": deliver,
                "text": ("scheduled result" if scheduled else "controlled follow-up") if deliver else "",
                "reason": "synthetic new development" if deliver else "no change",
            })
            self.send_json({"choices": [{"message": {"role": "assistant", "content": answer}}]})
            return
        if "RECOVERY" not in latest:
            self.send_error(400)
            return
        if latest != "RECOVERY" or not body.get("stream"):
            # Side workers may inspect the same source text. Only the actual
            # streamed conversation is the crash/recovery probe.
            self.send_json({"choices": [{"message": {"role": "assistant", "content": "Recovery fixture"}}]})
            return
        with self.server.lock:
            self.server.recovery_calls += 1
            first = self.server.recovery_calls == 1
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.end_headers()
        chunks = ["interrupted draft"] if first else ["recovered", " ", "final"]
        for chunk in chunks:
            self.wfile.write(("data: " + json.dumps({
                "choices": [{"index": 0, "delta": {"content": chunk}}],
            }) + "\n\n").encode())
            self.wfile.flush()
        if first:
            self.server.chunk_sent.set()
            self.server.release.wait(timeout=60)
            return
        self.wfile.write(b'data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n')

    def send_json(self, value):
        data = json.dumps(value).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)


def wait_for(fn, timeout=35):
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        result = fn()
        if result:
            return result
        time.sleep(.2)
    raise AssertionError("timed out waiting for expected runtime state")


def smoke(binary):
    fixture = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Model)
    fixture.recovery_calls = 0
    fixture.browser_url = os.getenv("SPROUT_TEST_CHROMIUM_PUBLIC_URL")
    fixture.release = threading.Event()
    fixture.chunk_sent = threading.Event()
    fixture.lock = threading.Lock()
    thread = threading.Thread(target=fixture.serve_forever, daemon=True)
    thread.start()
    results = []
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with isolated_instance(binary) as (binary, env):
            home = env["SPROUT_HOME"]
            configure_model(env, fixture.server_port, "fixture")
            if fixture.browser_url:
                env["SPROUT_BROWSER"] = os.getenv("SPROUT_TEST_CHROMIUM") or "auto"

            def cli(*args):
                return subprocess.run([binary, *args], env=env, check=True, timeout=42,
                                      cwd=env["SPROUT_WORKSPACE_DIR"],
                                      capture_output=True, text=True).stdout.strip()

            def api(path, value=None, method=None):
                data = None if value is None else json.dumps(value).encode()
                request = urllib.request.Request(
                    address + path, method=method, data=data,
                    headers={"Content-Type": "application/json"})
                with opener.open(request, timeout=8) as response:
                    return json.load(response)

            def final(work_id):
                rows = work_snapshot(env, session)
                return next((row for row in rows if row["id"] == work_id
                             and row["state"] in {"completed", "failed", "cancelled"}), None)

            def replay_until(kind, after=0):
                records = []
                with opener.open(address + events + f"?afterSeq={after}", timeout=8) as stream:
                    while line := stream.readline():
                        if line.startswith(b"data: "):
                            event = json.loads(line[6:])
                            assert event["type"] in {"message.created", "work.queued", "work.running", "work.completed"}, event
                            records.append(event)
                            if event["type"] == kind:
                                return records
                raise AssertionError(f"event {kind} not found")

            try:
                address = cli("start")
                assert cli("ui", "--no-open") == address
                assert api("/healthz") == {"name": "sprout", "ready": True}
                results.append("background start, readiness and UI")
                session = api("/api/v1/sessions", {"title": "Recovery test"})["id"]
                events = f"/api/v1/sessions/{session}/events"
                send = f"/api/v1/sessions/{session}/messages"
                payload = {"id": session + "-restart", "text": "RECOVERY"}
                work = api(send, payload)
                assert api(send, payload)["id"] == work["id"]
                # Unreviewed text is buffered. Crash after the provider wrote
                # its first chunk and before the model finished the answer.
                assert fixture.chunk_sent.wait(12), work_snapshot(env, session)
                assert all(m["text"] != "interrupted draft" for m in api(send))
                pid = int(re.search(r"PID (\d+)", cli("status"))[1])
                os.kill(pid, signal.SIGKILL)
                fixture.release.set()
                address = cli("start")
                done = wait_for(lambda: final(work["id"]))
                assert done["state"] == "completed" and done["result"] == "recovered final", done
                queued = replay_until("work.queued")[-1]
                assert queued["workId"] == work["id"]
                replay = replay_until("work.completed", queued["seq"])
                replies = [e["data"]["text"] for e in replay
                           if e["type"] == "message.created" and e["data"]["role"] == "assistant"]
                assert replies == ["recovered final"] and replay[-1]["workId"] == work["id"], replay
                history = api(send)
                assert [m["text"] for m in history] == ["RECOVERY", "recovered final"], history
                assert fixture.recovery_calls == 2, fixture.recovery_calls
                results.append("SIGKILL recovery, SSE replay cursor and one complete reply")

                def research(signal, text):
                    api("/api/v1/hooks/events", {"id": signal, "text": text, "sessionId": session, "research": True})
                    return wait_for(lambda: next((w for w in work_snapshot(env, session) if w["text"] == text), None))

                settings = f"/api/v1/followup?sessionId={session}"
                api(settings, {"followups": False}, "PUT")
                hidden = research("paused", "RESEARCH when paused")
                assert wait_for(lambda: final(hidden["id"]))["result"] == "follow-up paused"
                assert len(api(send)) == 2
                api(settings, {"followups": True}, "PUT")
                visible = research("resumed", "RESEARCH after resume")
                assert wait_for(lambda: final(visible["id"]))["state"] == "completed"
                wait_for(lambda: "controlled follow-up" in [m["text"] for m in api(send)])
                results.append("research decision, paused delivery and resumed follow-up")

                candidate = {"id": "external-signal", "sessionId": session,
                             "text": "RESEARCH a configured signal", "research": True}
                api("/api/v1/hooks/events", candidate)
                api("/api/v1/hooks/events", candidate)
                wait_for(lambda: [m["text"] for m in api(send)].count("controlled follow-up") == 2)
                candidates = [w for w in work_snapshot(env, session)
                              if w["text"] == candidate["text"]]
                assert len(candidates) == 1 and candidates[0]["state"] == "completed", candidates
                results.append("event-driven research and signal deduplication")

                task_list = f"/api/v1/tasks?sessionId={session}"
                due = datetime.datetime.now(datetime.timezone.utc).isoformat()
                for case, state in [("RESEARCH SCHEDULED CHANGED", "delivered"), ("RESEARCH SCHEDULED UNCHANGED", "succeeded")]:
                    task = api("/api/v1/tasks", {"sessionId": session, "mode": "followup", "dueAt": due, "text": case})
                    wait_for(lambda: any(row["id"] == task["id"] and row["state"] == state for row in api(task_list)))
                history = [message["text"] for message in api(send)]
                assert history.count("scheduled result") == 1
                assert not any("SCHEDULED" in text for text in history)
                results.append("scheduled research limits connectors to reads, exposes device tools, delivers changes, and suppresses unchanged results")

                invalid = {"id": "invalid-expiry", "sessionId": session, "text": "invalid expiry",
                           "expiresAt": "0000-01-01T00:00:00Z"}
                try:
                    api("/api/v1/hooks/events", invalid)
                    raise AssertionError("accepted an event outside the supported year range")
                except urllib.error.HTTPError as error:
                    assert error.code == 400, error
                api("/api/v1/hooks/events", {
                    "id": "normalized-expiry", "sessionId": session, "text": "normalized expiry",
                    "expiresAt": "2099-01-02T00:00:00+20:00",
                })
                wait_for(lambda: any(message["text"] == "normalized expiry" for message in api(send)))
                results.append("invalid event expiry rejected, non-UTC expiry normalized and delivered")
                if fixture.browser_url:
                    browser_work = api(send, {"text": "BROWSER_CRASH_FIXTURE"})
                    done = wait_for(lambda: final(browser_work["id"]))
                    assert done.get("result") == "browser fixture opened", done
                    run_list = f"/api/v1/sessions/{session}/browser-runs"
                    run = next(r for r in api(run_list)["runs"] if r["workId"] == browser_work["id"])
                    assert run["status"] == "ready", run
                    profiles = Path(home) / "browser-profiles"
                    assert sum(p.is_dir() for p in profiles.glob("sprout-chromium-*")) == 1
                    pid = int(re.search(r"PID (\d+)", cli("status"))[1])
                    os.kill(pid, signal.SIGKILL)
                    address = cli("start")
                    recovered_run = api(run_list + "/" + run["id"])
                    assert recovered_run["status"] == "interrupted" and recovered_run["controller"] == "none", recovered_run
                    wait_for(lambda: not list(profiles.glob("sprout-chromium-*")), timeout=8)
                    results.append("browser tool, forced restart, interrupted status and abandoned profile cleanup")

                cli("stop")
                assert cli("status") == "Sprout is stopped"
                results.append("graceful stop")
            finally:
                with contextlib.suppress(OSError, subprocess.SubprocessError):
                    cli("stop")
    finally:
        fixture.release.set()
        fixture.shutdown()
        fixture.server_close()
    return {"ok": True, "checks": results}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", default="build/sprout", type=Path)
    args = parser.parse_args()
    print(json.dumps(smoke(str(args.binary.resolve())), indent=2))
