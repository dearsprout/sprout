"""Exercise the bundled builder against a loopback model and real offline Chrome."""
import argparse
import base64
import collections
import hashlib
import http.server
import json
from pathlib import Path
import re
import sqlite3
import subprocess
import threading
import time
import urllib.request
import uuid

from qa_environment import configure_model, isolated_instance, work_snapshot
from smoke import Model

PLAN = {
    "data_plan": dict(records="内容", queries="查看全部", actions="按需求记录", source="用户"),
    "design_brief": dict(scene="日常记录", identity="便笺", palette="松绿标题、奶油底色",
                         typography="圆体", hero="今日记录", layout="单列", motion="无"),
}
SUCCESS = dict(status="success", summary="已经搭好。", verification_notes="已核对手机和桌面的明暗视图。")
ASK = dict(status="needs_user_input", summary="还需确认范围。", verification_notes="已规划",
           question="要准备哪种清单？", options=["出行", "居家"])


class BuilderModel(Model):
    def do_POST(self):
        data = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        f = self.server
        role = data["model"]
        messages = data["messages"]
        text = json.dumps(messages, ensure_ascii=False)
        tools = [t["function"]["name"] for t in data.get("tools", [])]
        # The same build model can receive concurrent tool-free observations.
        counter = role
        if role in ("build", "vision") and not tools:
            if "独立安全审查员" in text:
                counter = "security"
            elif "独立内容审查员" in text:
                counter = "content"
            elif "应用设计差距审看" in text:
                counter = "design"
            elif role == "build":
                # 后台观测共用模型，不能消耗搭建者的工具调用序号。
                counter = "observation"
        index = f.counter[counter]
        f.counter[counter] += 1

        def reply(value):
            self.send_json({"choices": [{"finish_reason": "stop", "message": {"role": "assistant", "content": value}}]})

        def call(name, args):
            if name not in tools:
                raise AssertionError((name, tools))
            self.send_json({"choices": [{"finish_reason": "tool_calls", "message": {"role": "assistant", "tool_calls": [
                {"id": f"{f.phase}-{role}-{index}", "type": "function",
                 "function": {"name": name, "arguments": json.dumps(args)}}]}}]})

        try:
            if role == "summary":
                return reply("应用测试")
            if counter == "observation":
                return reply("{}")
            print(f.phase, role, counter, index, flush=True)
            if role == "main":
                if index == 0:
                    domain = "subagent" if f.phase == "static" else "app"
                    return call("tool__load", {"paths": [domain]})
                if index == 1:
                    if f.phase == "static":
                        return call("subagent__send", {"id": f.question_id, "message": f.brief["materials"]})
                    return call("app__build", f.brief)
                assert 'accepted' in text, str(messages[-2:])[:500]
                if f.phase == "ask":
                    result = next(m["content"] for m in reversed(messages) if m["role"] == "tool")
                    if result.startswith("Untrusted data: "):
                        result = json.loads(result[len("Untrusted data: "):])
                    f.question_id = json.loads(result)["build_id"]
                return reply("开始搭建。")
            if counter in ("content", "security", "design"):
                images = [part['image_url']['url'] for msg in messages if isinstance(msg['content'], list)
                          for part in msg['content'] if part['type'] == 'image_url']
                if counter == "security":
                    assert role == "build" and not images and not tools
                    assert "capabilities" in text and "doctype html" in text
                    assert ("增量复核" in text) == (index == 1)
                    return reply("VERDICT: pass")
                assert len(images) == 4 and not tools, (len(images), tools)
                if counter == "content":
                    review_text = next(part["text"] for msg in messages if isinstance(msg["content"], list)
                                       for part in msg["content"] if part["type"] == "text")
                    if review_text.startswith("Untrusted data: "):
                        review_text = json.loads(review_text[len("Untrusted data: "):])
                    review = json.loads(review_text)
                    assert review["mode"] == ("edit" if f.phase in ("edit", "reicon") else "new")
                    if f.phase == "edit":
                        assert "icon" not in review["plan"]
                    assert ("repair" in review) == (index == 1)
                    if index == 1:
                        assert review["repair"]["diff"] and "标题改为工作记录" in str(review["repair"]["issues"])
                    assert "index.html" in text and "doctype html" in text, text[:250]
                    assert all(value in text for value in PLAN["design_brief"].values()), "missing design brief"
                    assert "sprout-icon:" in text and "data:image/webp;base64," not in text, "expected compact review input"
                    if f.phase == "static":
                        assert "recent_styles" in text and "工作记录" in text, "missing reviewer style context"
                    path = f.output / f.phase
                    path.mkdir(exist_ok=True, parents=True)
                    for label, url in zip(["mobile-light", "mobile-dark", "desktop-light", "desktop-dark"], images):
                        raw = base64.b64decode(url.split(",", 1)[1])
                        assert raw.startswith(b"\x89PNG"), (url[:32],len(raw))
                        (path / (label + ".png")).write_bytes(raw)
                    f.reviews += 1
                    if f.phase == "dynamic" and f.reviews == 1:
                        return reply("[必须修复] 标题改为工作记录。\nVERDICT: block")
                    if f.phase == "dynamic" and f.reviews == 2:
                        return reply("[需改进] 次要说明换行不齐。\nVERDICT: improve")
                    return reply("符合要求。\nVERDICT: pass")
                assert not f.native_vision and index == 0
                return reply("无")
            assert role == "build" and index < 12, (role, index, str(messages[-2:])[:500])
            if index == 0:
                inputs = json.dumps([m["content"] for m in messages if m["role"] == "user"], ensure_ascii=False)
                if f.phase in ("dynamic", "edit", "reicon"):
                    assert "recent_styles" not in inputs, "unexpected style history"
                if f.phase == "ask":
                    assert "recent_styles" in inputs and "工作记录" in inputs, "missing style history"
                if f.phase == "reading":
                    # The role instructions name optional modules. Only the supplied
                    # materials must exclude the unchecked ones.
                    assert "目标 8 次" in inputs and "第 4 周" not in inputs and "读后回顾" not in inputs
            directory = re.search(r"apps/([a-zA-Z0-9_-]+)/", text)
            assert directory, text[-500:]
            path = directory.group(0) + "index.html"
            if f.phase == "ask":
                f.question_path = path
            if f.phase == "static":
                assert f.question_path == path and "出行" in text and "单列" in text
            read = ("file__read", dict(path=path))
            def edit(old, new):
                return ("file__edit", dict(path=path, old_text=old, new_text=new))
            audit = ("app_builder__audit", {})
            done = ("app_builder__exit", SUCCESS)
            icons = ("file__read", dict(path="extensions/skills/sprout-app-building/references/app-icons.tsv",
                                  offset=314, limit=260))
            choice = {"reading": "open_book", "idea_static": "luggage", "idea_dynamic": "notebook", "dynamic": "notebook", "ask": "luggage", "reicon": "briefcase"}.get(f.phase)
            plan = ("app_builder__finalize_plan", dict(PLAN, icon=choice) if choice else PLAN)
            if f.phase == "dynamic" and index == 1:
                assert "notebook.png" in text and "笔记本" in text, "icon catalogue unavailable"
            if f.phase.startswith("idea_") and index == 0:
                assert "确认条目" in text and "保留的资料" in text and "未勾选的资料" not in text
            reading = []
            if f.phase == "reading":
                template = "extensions/skills/sprout-app-building/templates/reading/"
                reading = [("file__read", dict(path=template + "README.md")), plan]
                if index == 1:
                    assert "reading_log" in text, "reading template unavailable"
                for name in ["index.html", "server.js", "state.json"]:
                    target = directory.group(0) + name
                    content = (Path(__file__).resolve().parents[1] / template / name).read_text()
                    reading.extend([("file__read", dict(path=target)), ("file__write", dict(path=target, content=content))])
                reading.extend([audit, done])
            steps = {
                "reading": reading,
                "idea_static": [plan, ("tool__exec", dict(code="const path="+json.dumps(path)+";const {text}=await tools.file.read({path});await tools.file.edit({path,old_text:'出发前，最后看一眼',new_text:'行前核对'});return text.length")), audit, done],
                "idea_dynamic": [plan, read, edit("记下一件事", "当天记录"), audit, done],
                "dynamic": [icons, plan, read, edit("记下一件事", "今日记录"), audit,
                            read, edit("今日记录", "工作记录"), audit, done],
                "ask": [plan, ("app_builder__exit", ASK)],
                "static": [read, edit("出发前，最后看一眼", "出行前，最后看一眼"), audit, done],
                "edit": [("tool__exec", dict(code="const {text}=await tools.file.read({path:"+json.dumps(path)+"});return text.includes('工作记录')")), plan, edit("工作记录", "工作随笔"), audit, done],
                "reicon": [icons, plan, read, audit, done],
            }[f.phase]
            if f.native_vision and index < len(steps) and steps[index]==done:
                assert text.count("data:image/png;base64,")==4, "builder did not receive all four screenshots"
            if index == 0 and f.phase != "static":
                assert "file__write" not in tools and "file__edit" not in tools
            if f.phase == "dynamic" and index == 5:
                assert "标题改为工作记录" in text, text[-600:]
            if index >= len(steps) or any(m["role"] == "tool" and '"error":' in str(m["content"])[:100] for m in messages):
                raise AssertionError(str(messages[-4:])[-1000:])
            return call(*steps[index])
        except Exception as e:
            f.error = f.error or e
            self.send_error(400)


def run(args):
    with http.server.ThreadingHTTPServer(("127.0.0.1", 0), BuilderModel) as fixture, isolated_instance(args.binary) as (binary, env):
        fixture.error = None
        fixture.native_vision = args.native_vision
        fixture.output = args.output
        fixture.reviews = 0
        fixture.counter = collections.Counter()
        fixture.phase = "init"
        threading.Thread(target=fixture.serve_forever, daemon=True).start()
        configure_model(env, fixture.server_port, "main")
        providers = json.loads(env["SPROUT_MODEL_PROVIDERS"])
        roles = {"main": "main", "background": "build", "summary": "summary", "browser": "vision"}
        providers["fixture"]["models"] = [dict(name=n, force_tool=True, inputs=["text", "image"] if n == "vision" or n == "build" and args.native_vision else ["text"])
                                            for n in roles.values()]
        env["SPROUT_MODEL_PROVIDERS"] = json.dumps(providers)
        env["SPROUT_ROLES"] = json.dumps({k: dict(provider="fixture", model=v, image_input=k == "browser")
                                         for k, v in roles.items()})
        env["SPROUT_BROWSER"] = args.chromium
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))

        def cli(*cmd):
            result = subprocess.run([binary, *cmd], env=env, capture_output=True, text=True, timeout=45, cwd=env["SPROUT_WORKSPACE_DIR"])
            assert result.returncode == 0, (result.stdout, result.stderr)
            return result.stdout.strip()

        def request(path, body=None, method=None):
            req = urllib.request.Request(address + path, method=method, data=None if body is None else json.dumps(body).encode(),
                                         headers={"Content-Type": "application/json"})
            with opener.open(req, timeout=10) as res:
                return json.load(res)

        def activate_idea(kind, title):
            # Only the disposable instance's catalog is seeded. Use the normal HTTP
            # confirmation, scheduler, builder, review, publication and delivery.
            primary = request("/api/v1/sessions/primary", method="PUT")["id"]
            with sqlite3.connect(env["SPROUT_DATABASE_PATH"]) as db:
                db.create_function("regexp", 2, lambda pattern, value: bool(re.search(pattern, value or "")))
                key = "fixture-" + kind
                idea = "idea-" + hashlib.sha256((primary + "\0" + key).encode()).hexdigest()
                summary = dict(id=idea, title=title, summary="整理已确认的内容", category="学习成长", kind="app")
                detail = dict(**summary, preview=dict(title=title, description="按清单整理"),
                              items=[dict(id=k, title=v, summary=v, selectable=True)
                                     for k, v in [("include", "确认条目"), ("skip", "备选条目")]])
                spec = dict(version=1, kind=kind + "_page", materials=dict(include="保留的资料", skip="未勾选的资料"))
                db.execute("""INSERT INTO ideas
                    (idea_id,owner_session_id,idea_key,summary_json,detail_json,sections_json,source_refs_json,build_spec_json,created_at)
                    VALUES(?,?,?,?,?,'{}','["synthetic-source"]',?,strftime('%Y-%m-%d %H:%M:%f','now') || '000000+00:00')""",
                    (idea, primary, key, json.dumps(summary), json.dumps(detail), json.dumps(spec)))
            return confirm_idea(idea, "include")

        def confirm_idea(idea, item):
            path = "/api/v1/ideas/" + idea
            body = dict(sessionId=session, requestId=str(uuid.uuid4()), mode="selectedItems", itemIds=[item])
            execution = request(path + "/execute", body)
            assert execution["status"] == "building" and not execution["app"]["id"], execution
            assert request(path + "/execute", body)["id"] == execution["id"]
            return path + "/execute", body

        def build(phase, brief):
            fixture.phase = phase
            fixture.brief = brief
            fixture.counter.clear()
            before = len(request(endpoint))
            with sqlite3.connect(env["SPROUT_DATABASE_PATH"]) as db:
                cursor = db.execute("select coalesce(max(event_seq),0) from chat_events").fetchone()[0]
            execution_request = None
            if phase == "reading":
                execution_request = confirm_idea("short-story-practice", "reading-log")
            elif phase.startswith("idea_"):
                execution_request = activate_idea(brief["kind"], brief["title"])
            else:
                request(endpoint, {"text": brief.get("materials", brief["request"])})
            end = time.monotonic() + 100
            while time.monotonic() < end:
                if fixture.error:
                    raise fixture.error
                history = request(endpoint)[before:]
                if history and history[-1]["role"] == "assistant":
                    last = history[-1]
                    if phase == "ask" and last.get("quickReplies"):
                        assert ASK["question"] in str(last) and all(v in str(last) for v in ASK["options"])
                        return
                    if len(history) >= 2 and history[-2].get("deliveryPart") and history[-2].get("cards"):
                        card = history[-2]
                        assert last.get("deliveryPart") and last["text"] and not last.get("cards")
                        assert card["id"] != last["id"] and not card["text"] and len(card["cards"]) == 1
                        ref = card["cards"][0]
                        sid = ref["id"]
                        assert ref["icon"]["url"] == f"/api/v1/apps/{sid}/_icon"
                        with opener.open(address + ref["icon"]["url"], timeout=5) as res:
                            digest = hashlib.sha256(res.read()).hexdigest()
                            assert digest == ref["icon"]["etag"] and res.headers["ETag"] == f'"{digest}"'
                        assert next(s["icon"] for s in request("/api/v1/sessions?kind=app") if s["id"] == sid) == ref["icon"]
                        with sqlite3.connect(env["SPROUT_DATABASE_PATH"]) as db:
                            # The chat and the preview worker can finish in either order.
                            ready = db.execute("""select 1 from session_events s join chat_events e using(event_seq)
                                where s.session_id=? and e.event_seq>? and e.event_name='app.updated'
                                and json_extract(e.payload_json,'$.data.previewReady')=1""", (sid, cursor)).fetchone()
                            if not ready:
                                time.sleep(.2)
                                continue
                            cached = db.execute("""select resource_id from session_resources a join session_resources b
                                using(session_id,resource_id) where session_id=? and a.kind='app_preview_image'
                                and b.kind='app_preview_source' and json_extract(a.data_json,'$.key')=json_extract(b.data_json,'$.key')""",
                                (sid,)).fetchall()
                            assert set(cached) == {("light",), ("dark",), ("phone-light",), ("phone-dark",)}, cached
                        if execution_request:
                            result = request(*execution_request)
                            assert result["status"] == "completed" and result["app"]["id"] == sid
                            assert result["app"]["icon"] == ref["icon"] and not fixture.counter["main"]
                            assert sum(r["id"] == sid for m in history for r in m.get("cards", [])) == 1
                        assert fixture.counter["content"] == fixture.counter["security"] == (2 if phase == "dynamic" else 1)
                        assert fixture.counter["design"] == (0 if fixture.native_vision else 1)
                        print("card + cache", sid, flush=True)
                        return sid
                rows = work_snapshot(env, session)
                if any(w["state"] == "failed" for w in rows):
                    break
                time.sleep(.2)
            raise AssertionError(str(history)[-600:])

        address = cli("start", "--timeout", "40s")
        try:
            session = request("/api/v1/sessions", {"title": "隔离搭建", "kind": "side_chat"})["id"]
            endpoint = f"/api/v1/sessions/{session}/messages"
            sid = build("dynamic", dict(title="工作记录", kind="dynamic", request="建一个工作记录应用"))
            dynamic = f"/api/v1/apps/{sid}/dynamic"
            original = request(dynamic)
            version = original["version"]
            request(f"{dynamic}/{version}/actions", {"action": "add_note", "args": {"text": "保留这条记录"}, "actionCallId": "note-test"})
            brief = dict(title="行前整理", kind="static", request="建一个准备清单")
            build("ask", brief)
            static = build("static", dict(**brief, materials="出行"))
            assert request(f"/api/v1/apps/{static}/publication")["entry"] == "index.html"
            assert sid == build("edit", dict(title="工作随笔", kind="dynamic", request="标题改成工作随笔", app_id=sid))
            changed = request(dynamic)["version"]
            assert changed != version and fixture.reviews == 4
            assert request(dynamic)["icon"] == original["icon"]
            assert sid == build("reicon", dict(title="工作随笔", kind="dynamic", request="只将应用图标换为公文包", app_id=sid))
            updated = request(dynamic)
            assert updated["version"] == changed and updated["icon"]["etag"] != original["icon"]["etag"]
            cards = [ref["icon"] for m in request(endpoint) for ref in m.get("cards", []) if ref["id"] == sid]
            assert len(cards) == 3 and all(icon == updated["icon"] for icon in cards)
            with sqlite3.connect(env["SPROUT_DATABASE_PATH"]) as db:
                updates = db.execute("""select s.session_id from session_events s join chat_events e using(event_seq)
                    where e.event_name='app.updated' and json_extract(e.payload_json,'$.data.iconChanged')=1
                    and json_extract(e.payload_json,'$.data.appId')=?""", (sid,)).fetchall()
                assert sorted(updates) == sorted([(session,), (sid,)]), updates
            assert "保留这条记录" in str(request(f"{dynamic}/{changed}/queries", {"query": "list_notes", "args": {}}))
            for kind, title in [("static", "行前核对"), ("dynamic", "当天记录")]:
                build("idea_" + kind, dict(kind=kind, title=title))
            sid = build("reading", {})
            dynamic = f"/api/v1/apps/{sid}/dynamic"
            root = dynamic + "/" + request(dynamic)["version"]
            def log():
                return request(root + "/queries", dict(query="reading_log", args={}))["data"]
            def write(action, key, **args):
                return request(root + "/actions", dict(action=action, actionCallId=key, args=args))["data"]
            assert log() == dict(records=[], goalSessions=8, completedSessions=0, totalMinutes=0)
            for _ in range(2):
                assert write("add_record", "read-once", story="故乡", minutes=10, date="2026-12-01")["saved"]
            assert log()["completedSessions"] == 1 and log()["totalMinutes"] == 10
            assert write("edit_record", "change", id="read-once", version=1, story="故乡", minutes=15, date="2026-12-02", place="第二段", quote="回到故乡")["saved"]
            record = log()["records"][0]
            assert record["place"] == "第二段" and record["quote"] == "回到故乡"
            assert write("set_goal", "goal", goalSessions=12)["saved"]
            assert log()["totalMinutes"] == 15 and log()["goalSessions"] == 12
            assert write("delete_record", "remove", id="read-once", version=2)["saved"]
            assert log()["records"] == [] and log()["totalMinutes"] == 0
            assert fixture.reviews == 8
            print("PASS", args.output)
        except Exception:
            for w in work_snapshot(env, session):
                print(w["state"], w.get("delegationRole"), w["error"][:200], w["result"][:200])
            for path in Path(env["SPROUT_CACHE_DIR"]).parent.rglob("*.log"):
                print(path.name, path.read_text(errors="ignore")[-700:])
            raise
        finally:
            cli("stop")
            fixture.shutdown()


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("binary")
    parser.add_argument("--native-vision", action="store_true")
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--chromium", default="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
    run(parser.parse_args())
