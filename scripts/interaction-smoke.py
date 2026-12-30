"""Verify goal intake, assistant presence, and quick replies on an isolated daemon."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import contextlib
import http.server
import json
import os
from pathlib import Path
import subprocess
import threading
import urllib.error
import urllib.request

from smoke import Model, latest_history, wait_for
from qa_environment import isolated_instance, work_snapshot, configure_model


INTAKE = "帮我定一个个人兴趣目标"
GOAL = "Short Story Practice"
SUMMARY = "Read for ten minutes twice a week for four weeks. No reminders."
CHOICES = ["Suggest my first story", "Keep this goal as it is"]


class ReadingModel(Model):
    def do_POST(self):
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        last = latest_history(data["messages"])
        text = last.get("content", "")
        if text == INTAKE:
            if not self.server.release_intake.wait(timeout=15):
                self.send_error(504)
                return
            self.reply("What would you like to work on?")
        elif text == f"{GOAL}. {SUMMARY}":
            self.tools("load-goals", "tool__load", {"paths": ["goal", "chat"]})
        elif last.get("tool_call_id") == "load-goals":
            assert "goal.create" in text and "chat.create_options" in text, text[:200]
            self.tools("create-goal", "goal__create", {
                "body": f"{GOAL}\n{SUMMARY}",
                "title": GOAL,
                "summary": SUMMARY,
                "category": "interests",
            })
        elif last.get("tool_call_id") == "create-goal":
            if json.loads(text).get("title") != GOAL:
                self.send_error(422)
                return
            self.tools("offer-choices", "chat__create_options", {"options": CHOICES})
        elif last.get("tool_call_id") == "offer-choices":
            if len(json.loads(text).get("options", [])) != len(CHOICES):
                self.send_error(422)
                return
            self.reply(f"I added {GOAL}.")
        elif text in CHOICES:
            self.reply(f"I received: {text}")
        else:
            self.send_error(400)

    def reply(self, content):
        self.send_json({"choices": [{"finish_reason":"stop", "message": {"role": "assistant", "content": content}}]})

    def tools(self, call_id, name, args):
        self.send_json({"choices": [{"finish_reason":"tool_calls", "message": {"role": "assistant", "tool_calls": [{
            "id": call_id, "type": "function",
            "function": {"name": name, "arguments": json.dumps(args)},
        }]}}]})


def smoke(binary):
    fixture = http.server.ThreadingHTTPServer(("127.0.0.1", 0), ReadingModel)
    fixture.release_intake = threading.Event()
    threading.Thread(target=fixture.serve_forever, daemon=True).start()
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    try:
        with isolated_instance(binary) as (binary, env):
            configure_model(env, fixture.server_port, "reading-fixture")

            def cli(*args):
                return subprocess.run([binary, *args], env=env, check=True, timeout=42,
                                      cwd=env["SPROUT_WORKSPACE_DIR"],
                                      capture_output=True, text=True).stdout.strip()

            def request(path, body=None, expected=200, headers=None):
                data = None if body is None else json.dumps(body).encode()
                req = urllib.request.Request(address + path, data=data,
                                             headers={"Content-Type": "application/json", **(headers or {})})
                try:
                    with opener.open(req, timeout=8) as res:
                        assert res.status == expected, (res.status, expected)
                        return json.load(res)
                except urllib.error.HTTPError as error:
                    assert error.code == expected, (error.code, expected, path, error.read())
                    return None

            def event(path, match, headers=None):
                req = urllib.request.Request(address + path, headers=headers or {})
                with opener.open(req, timeout=8) as res:
                    for line in res:
                        if line.startswith(b"data: "):
                            value = json.loads(line[6:])
                            if match(value):
                                return value
                raise AssertionError(f"expected event not found in {path}")

            def finish(work):
                def find():
                    rows = work_snapshot(env, root.rsplit("/",1)[1])
                    return next((item for item in rows if item["id"] == work["id"]
                                 and item["state"] in {"completed", "failed", "cancelled"}), None)
                final = wait_for(find)
                assert final["state"] == "completed", final
                return final

            try:
                address = cli("start")
                assert request("/healthz")["ready"]
                root = "/api/v1/sessions/" + request("/api/v1/sessions", {"title": "Interaction fixture"}, expected=201)["id"]
                other = "/api/v1/sessions/" + request("/api/v1/sessions", {"title": "Different chat"}, expected=201)["id"]
                messages, status = root + "/messages", root + "/assistant-status"
                request(messages, {"text": INTAKE, "goalCategory": "foreign"}, expected=400)
                intake = request(messages, {"text": INTAKE, "goalCategory": "interests"}, expected=202)
                def working():
                    snapshot = request(status)
                    return snapshot if snapshot["status"] == "working" and snapshot.get("activityDescription") == "设置目标" else None

                active = wait_for(working)
                history = request(messages)
                assert active["workId"] == intake["id"] and active["messageId"] == history[0]["id"], active
                assert active["activityDescription"] == "设置目标"
                first = event(status + "/events", lambda _: True, {"Last-Event-ID": "old-revision"})
                assert first["revision"] == active["revision"] and first["messageId"] == active["messageId"]
                separate = request(other + "/assistant-status")
                assert separate["status"] == "online" and "messageId" not in separate
                fixture.release_intake.set()
                finish(intake)
                settled = event(status + "/events", lambda _: True, {"Last-Event-ID": active["revision"]})
                assert settled["status"] == "online"
                assert "activityDescription" not in settled and "messageId" not in settled

                creation = request(messages, {"text": f"{GOAL}. {SUMMARY}"}, expected=202)
                finish(creation)
                goals = request(root + "/goals")
                assert len(goals) == 1 and goals[0]["title"] == GOAL
                created = goals[0]
                assert created["summary"] == SUMMARY and created["category"] == "interests", created
                entries = request(f"{root}/goals/{created['id']}/entries")["entries"]
                assert len(entries) == 1, entries
                initial = entries[0]
                assert initial["kind"] == "created" and initial["title"] == GOAL and initial["body"] == SUMMARY, initial
                assert initial["createdAt"] == created["createdAt"]
                assert request(other + "/goals") == []
                assert request(messages)[-1]["role"] == "assistant"
                host = request(messages)[-1]
                offer = host["quickReplies"]
                assert [o["text"] for o in offer["options"]] == CHOICES
                assert "selectedId" not in offer
                emission = event(root + "/events", lambda x: x["type"] == "message.created"
                                 and x["data"]["id"] == host["id"])
                assert emission["data"]["quickReplies"] == offer
                url = f"{messages}/{host['id']}/quick-replies"
                selectable = offer["options"]
                request(url, {"choiceId": "unknown"}, expected=404)
                request(url, {"choiceId": [o["id"] for o in selectable]}, expected=400)
                request(f"{other}/messages/{host['id']}/quick-replies", {"choiceId": selectable[0]["id"]}, expected=404)
                choice = selectable[0]
                with ThreadPoolExecutor(max_workers=6) as pool:
                    submissions = list(pool.map(lambda _: request(url, {"choiceId": choice["id"]}, expected=202), range(6)))
                assert len({w["id"] for w in submissions}) == 1, submissions
                request(url, {"choiceId": selectable[1]["id"]}, expected=409)
                finished = finish(submissions[0])
                assert finished["result"] == f"I received: {choice['text']}"
                selected = event(root + "/events", lambda x: x["type"] == "message.updated"
                                 and x["data"]["id"] == host["id"],
                                 {"Last-Event-ID": str(emission["seq"])})
                assert selected["data"]["quickReplies"] == {**offer, "selectedId": choice["id"]}
                history = request(messages)
                accepted = [m for m in history if m["role"] == "user" and m["text"] == choice["text"]]
                reply = event(root + "/events", lambda x: x["type"] == "message.created"
                              and x["data"]["role"] == "user" and x.get("workId") == finished["id"],
                              {"Last-Event-ID": str(emission["seq"])})
                assert len(accepted) == 1 and accepted[0] == reply["data"]
                cli("stop")
                address = cli("start")
                history = request(messages)
                saved = next(m for m in history if m["id"] == host["id"])
                assert saved["quickReplies"] == {**offer, "selectedId": choice["id"]}
                assert request(url, {"choiceId": choice["id"]}, expected=202)["id"] == finished["id"]
            finally:
                fixture.release_intake.set()
                with contextlib.suppress(OSError, subprocess.SubprocessError):
                    cli("stop")
    finally:
        fixture.release_intake.set()
        fixture.shutdown()
        fixture.server_close()
    return {"ok": True, "checks": ["live activity and restart snapshots", "initial goal entry",
                                    "quick reply history, stream, invalid input and concurrent idempotency"]}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, default="build/sprout")
    args = parser.parse_args()
    print(json.dumps(smoke(str(args.binary.resolve())), ensure_ascii=False, indent=2))
