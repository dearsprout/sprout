"""Run the actual installer, CLI, HTTP service and updater on loopback.

Faults are compiled into temporary test executables via Go overlays. No test
flag, alternate migration path or mock service manager ships in the release.
"""
import contextlib
import hashlib
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import re
import signal
import socket
import sqlite3
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.request

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts"))
from qa_environment import isolated_instance

BOOT = ROOT / "internal/bootstrap"
STORE = ROOT / "internal/adapters/sqlite/common"
SCHEMA = int(re.search(r"^const SchemaVersion = (\d+)$", (STORE / "store.go").read_text(), re.M)[1])
AGENT = f"local.sprout.qa.update.{os.getpid()}"
PROBE = "CREATE TABLE upgrade_probe(id INTEGER PRIMARY KEY)"


def build(directory, version, upgrade=False):
    replacements = {}

    def overlay(path, *changes):
        text = path.read_text()
        for before, after in changes:
            assert before in text, before
            text = text.replace(before, after, 1)
        temp = directory / path.name
        temp.write_text(text)
        replacements[str(path)] = str(temp)

    overlay(BOOT / "service/autostart.go", ('const agentLabel = "local.sprout.server"', f'const agentLabel = "{AGENT}"'))
    if upgrade:
        overlay(STORE / 'store.go', (f'const SchemaVersion = {SCHEMA}', f'const SchemaVersion = {SCHEMA + 1}'))
        overlay(STORE / 'schema.sql', ('CREATE TABLE', PROBE + ';\nCREATE TABLE'))
        # Inject one future step into the normal registry, independent of its contents.
        overlay(STORE / 'migrate.go', ('map[int]migration{', """map[int]migration{
    SchemaVersion-1: func(ctx context.Context, tx *Tx) error {
        _, err := tx.ExecContext(ctx, "%s")
        return err
    },
""" % PROBE))
    overlay(BOOT / 'update' / 'update_files.go',
            ('j.Phase = phase', '''j.Phase = phase
 if os.Getenv("KILL_AT")==phase { syscall.Kill(os.Getpid(),syscall.SIGKILL) }'''),
            ('if err := os.Mkdir(dir,', '''if os.Getenv("FAIL_AT")=="space" {return syscall.ENOSPC}
 if err := os.Mkdir(dir,'''))
    overlay(BOOT / 'update' / 'update_install.go',
            ('running, err := cfg.waitIdle', '''if os.Getenv("KILL_AT")=="downloaded" {syscall.Kill(os.Getpid(),syscall.SIGKILL)}
 running, err := cfg.waitIdle'''),
            ('j := updateJournal{', '''if os.Getenv("KILL_AT")=="reserved" {syscall.Kill(os.Getpid(),syscall.SIGKILL)}
 j := updateJournal{'''),
            ('err = cfg.install(ctx,', '''if os.Getenv("KILL_AT")=="stopped" {syscall.Kill(os.Getpid(),syscall.SIGKILL)}
 err = cfg.install(ctx,'''),
            ('if err := syncDir(filepath.Dir(j.Binary))', '''if os.Getenv("KILL_AT")=="replaced" {syscall.Kill(os.Getpid(),syscall.SIGKILL)}
 if err := syncDir(filepath.Dir(j.Binary))'''),
            ('if err := os.Rename(j.stage()', '''if os.Getenv("KILL_AT")=="migrated" {syscall.Kill(os.Getpid(),syscall.SIGKILL)}
 if err := os.Rename(j.stage()'''),
            ('return j.mark(cfg.Home, "committed")', '''if os.Getenv("KILL_AT")=="healthy" {syscall.Kill(os.Getpid(),syscall.SIGKILL)}
 return j.mark(cfg.Home, "committed")'''))
    overlay(BOOT / 'database.go', ('if err := store.Migrate(ctx);', '''if os.Getenv("FAIL_AT")=="migration" {
  os.WriteFile(cfg.ConfigPath,[]byte("invalid"),0600)
  store.Pool.Exec("PRAGMA user_version=999")
  return errors.New("migration failed")
 }
 if err := store.Migrate(ctx);'''))
    overlay(BOOT / 'reset.go',
            ('go func() { servers <- privateServer.Serve(private)', '''go func() {
 if os.Getenv("SPROUT_MANAGED")=="1" && releaseinfo.BuildVersion=="0.2.0" {time.Sleep(1800*time.Millisecond)}
 servers <- privateServer.Serve(private)'''), ('cfg.Maintenance.Staging.Store(true)', '''if os.Getenv("FAIL_AT")=="start" {return errors.New("failed before readiness")}
 cfg.Maintenance.Staging.Store(true)'''))
    patch = directory / "overlay.json"
    patch.write_text(json.dumps({"Replace": replacements}))
    platform = subprocess.check_output(["go", "env", "GOOS", "GOARCH"], text=True).split()
    binary = directory / version / ("sprout-" + "-".join(platform))
    binary.parent.mkdir()
    subprocess.run(["go", "build", "-overlay", patch, "-ldflags",
                    "-X github.com/dearsprout/sprout/internal/bootstrap/release.BuildVersion=" + version,
                    "-o", binary, "./cmd/sprout"], cwd=ROOT, check=True)
    return binary


def wait_for(get, seconds=40):
    until = time.monotonic() + seconds
    while time.monotonic() < until:
        try:
            value = get()
            if value:
                return value
        except (OSError, ValueError):
            pass
        time.sleep(.1)
    raise AssertionError("timed out waiting for " + str(get))


class ReleaseTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        tmp = tempfile.TemporaryDirectory(dir="/tmp")
        cls.addClassCleanup(tmp.cleanup)
        cls.root = Path(tmp.name).resolve()
        cls.assets = {}
        for ver in ["0.1.0", "0.2.0", "0.3.0"]:
            upgrade = ver != "0.1.0"
            path = build(cls.root, ver, upgrade)
            platform = path.name[7:]
            entry = dict(file=path.name, size=path.stat().st_size, sha256=hashlib.sha256(path.read_bytes()).hexdigest())
            cls.assets[ver] = path, dict(version=ver, configVersion=1, schema=SCHEMA + int(upgrade),
                                        platforms={platform: entry}, releaseNotesUrl="")
            (path.parent / "manifest.json").write_text(json.dumps(cls.assets[ver][1]))
        cls.requests = []
        cls.responses = {}

        class Handler(SimpleHTTPRequestHandler):
            def __init__(self, *args, **kw):
                super().__init__(*args, directory=str(cls.root), **kw)

            def log_message(self, *args):
                pass

            def do_GET(self):
                cls.requests.append((self.path, dict(self.headers)))
                if self.path in cls.responses:
                    status, target = cls.responses[self.path]
                    self.send_response(status)
                    if target:
                        self.send_header("Location", target)
                        self.send_header("Set-Cookie", "session=private")
                    self.end_headers()
                    return
                super().do_GET()

        cls.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        cls.addClassCleanup(cls.server.server_close)
        cls.addClassCleanup(cls.server.shutdown)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.base = "http://127.0.0.1:%d" % cls.server.server_port

    def publish(self, version, bad=False):
        asset, manifest = self.assets[version]
        dst = self.root / asset.name
        dst.unlink(missing_ok=True)
        os.link(asset, dst)
        manifest = json.loads(json.dumps(manifest))
        if bad:
            next(iter(manifest["platforms"].values()))["sha256"] = "0" * 64
        (self.root / "manifest.json").write_text(json.dumps(manifest, indent=2))

    def setUp(self):
        self.requests.clear()
        self.responses.clear()
        self.publish("0.1.0")
        scope = isolated_instance(self.assets["0.1.0"][0])
        _, self.env = scope.__enter__()
        self.addCleanup(scope.__exit__, None, None, None)
        self.env["SPROUT_RELEASE_URL"] = self.base
        self.home = Path(self.env["SPROUT_HOME"])
        self.binary = Path(self.env["HOME"]) / ".local/bin/sprout"
        self.db = self.home / "sprout.db"
        self.may_start = False
        self.addCleanup(self.stop)

    def stop(self):
        if self.may_start and self.binary.exists():
            if (self.home / "update-journal.json").exists():
                self.cli("start")
            self.cli("stop")

    def cli(self, *args, success=True, **extra):
        if args[0] == "start":
            self.may_start = True
        p = subprocess.run([self.binary, *args], env={**self.env, **extra}, capture_output=True, timeout=90)
        self.assertEqual(p.returncode == 0, success, (args, p.stdout, p.stderr))
        return p.stdout

    def install(self, *args, success=True):
        if "--no-start" not in args:
            self.may_start = True
        p = subprocess.run(["sh", "-s", "--", *args], input=(ROOT/"install.sh").read_bytes(),
                           env=self.env, start_new_session=True, capture_output=True, timeout=90)
        self.assertEqual(p.returncode == 0, success, (p.stdout, p.stderr))
        self.assertFalse((Path(self.env['HOME']) / 'Library/LaunchAgents').exists())
        return p.stdout

    def status(self):
        return json.loads(self.cli("status", "--json"))

    def api(self, method="GET", path="", data=None):
        address = self.status()["url"] + "/api/v1/server/update" + path
        request = urllib.request.Request(address, method=method,
                                         headers={"Content-Type": "application/json"},
                                         data=None if data is None else json.dumps(data).encode())
        with urllib.request.build_opener(urllib.request.ProxyHandler({})).open(request, timeout=5) as res:
            return json.load(res)

    def check(self, version, running=True):
        schema = self.assets[version][1]["schema"]
        if running:
            self.assertEqual(self.status()["version"], version)
        else:
            self.assertFalse(self.status()["ready"])
        self.assertEqual(json.loads(self.cli("version", "--json"))["version"], version)
        with contextlib.closing(sqlite3.connect(self.db)) as db:
            self.assertEqual(db.execute("pragma user_version").fetchone()[0], schema)
            self.assertEqual(db.execute("pragma foreign_key_check").fetchall(), [])
            self.assertEqual(db.execute("SELECT count(*) FROM sqlite_schema WHERE name='upgrade_probe'").fetchone()[0],
                             int(schema > SCHEMA))
        self.assertFalse((self.home / "update-journal.json").exists())
        self.assertFalse(list(self.home.glob(".update-*")))
        self.assertFalse(list(self.binary.parent.glob("sprout.*")))

    def test_upgrade_without_start(self):
        self.install("--no-start", "--no-autostart")
        self.assertEqual([path for path, _ in self.requests],
                         ["/manifest.json", "/0.1.0/" + self.assets["0.1.0"][0].name])
        config = b"version: 1\n# preserve this comment\n"
        path = self.home / "config.yaml"
        path.touch(mode=0o600, exist_ok=False)
        path.write_bytes(config)
        self.cli("migrate")
        with contextlib.closing(sqlite3.connect(self.db, isolation_level=None)) as db:
            db.execute("UPDATE user_settings SET revision=17")
        original = self.db.read_bytes()
        self.publish("0.2.0")
        self.cli("update", "--no-start", success=False, FAIL_AT="migration")
        self.check("0.1.0", running=False)
        result = json.loads((self.home / "update.json").read_text())["lastResult"]
        self.assertEqual(result["error"]["code"], "update_migration_failed")
        self.assertEqual(self.db.read_bytes(), original)
        self.assertEqual(path.read_bytes(), config)
        self.cli("update", "--no-start")
        self.check("0.2.0", running=False)
        with contextlib.closing(sqlite3.connect(self.db)) as db:
            self.assertEqual(db.execute("SELECT revision FROM user_settings").fetchone()[0], 17)

    def test_release_redirects_and_version_selection(self):
        latest = "/account/project/releases/latest/download"
        self.env["SPROUT_RELEASE_URL"] = self.base + latest + "/"
        for version, pinned in [("0.1.0", False), ("0.2.0", True), ("0.3.0", False)]:
            asset = self.assets[version][0].name
            fixed = "/account/project/releases/download/v" + version
            manifest = (fixed if pinned else latest) + "/manifest.json"
            self.responses[manifest] = (302, self.base + f"/{version}/manifest.json?signature=test")
            self.responses[fixed + "/" + asset] = (302, f"/{version}/{asset}?signature=test")
            self.requests.clear()
            args = ["--version", version] if pinned else []
            self.install("--no-start", "--no-autostart", *args)
            self.assertEqual(json.loads(self.cli("version", "--json"))["version"], version)
            self.assertEqual([path for path, _ in self.requests], [
                manifest, f"/{version}/manifest.json?signature=test",
                fixed + "/" + asset, f"/{version}/{asset}?signature=test"])
            for _, headers in self.requests:
                self.assertFalse({"cookie", "authorization", "referer"} & {k.lower() for k in headers})

        self.binary.unlink()
        self.install("--no-start", "--no-autostart", "--version", "0.2.0")
        self.assertEqual(json.loads(self.cli("version", "--json"))["version"], "0.2.0")

    def test_installer_download_errors(self):
        for code, location, message in [
                (200, "", "文件为空"), (204, "", "204"), (302, "", "302"), (404, "", "404"),
                (302, "/manifest.json", "下载失败"), (302, "file:///manifest.json", "下载失败"),
                (302, "http://example.invalid/download", "非回环地址"),
                (302, self.base.replace("://", "://user@") + "/manifest.json", "下载失败")]:
            with self.subTest(code=code, location=location):
                self.requests.clear()
                self.responses["/manifest.json"] = (code, location)
                p = subprocess.run(["sh", ROOT / "install.sh", "--no-autostart", "--no-start"],
                                   env=self.env, capture_output=True, timeout=10)
                self.assertNotEqual(p.returncode, 0)
                self.assertIn(message, p.stderr.decode())
                self.assertEqual(len(self.requests), 6 if location == "/manifest.json" else 1)
                self.assertFalse(self.binary.exists())

    def test_install_and_upgrade(self):
        self.assertIn(b"PATH=", self.install("--no-start", "--listen", "127.0.0.1:0"))
        self.assertFalse(self.status()["ready"])
        self.cli("start")
        self.check("0.1.0")
        self.assertEqual(self.api()["mode"], "notify")
        self.assertEqual(self.api("PATCH", data={"mode": "off"})["mode"], "off")
        self.publish("0.2.0")
        self.install()
        self.check("0.2.0")
        self.assertEqual(self.api()["mode"], "off")
        self.publish("0.3.0")
        self.assertEqual(self.api("POST", "/check")["state"], "available")
        self.publish("0.2.0")
        op = self.api("POST", "/apply")["operationId"]
        wait_for(lambda: (json.loads((self.home / "update.json").read_text()).get("lastResult") or {}).get("id") == op)
        self.check("0.3.0")
        self.assertTrue(self.api()["lastResult"]["success"])
        self.cli("update", "--version", "0.1.0", success=False)
        self.check("0.3.0")
        for url, headers in self.requests:
            self.assertNotIn("?", url)
            self.assertFalse({"Cookie","Authorization","Sprout-Client"} & set(headers))

    @unittest.skipUnless(sys.platform == "darwin" and os.getenv("SPROUT_TEST_LAUNCHD") == "1", "requires a macOS GUI session")
    def test_launchd_same_port_delayed_control(self):
        with socket.socket() as sock:
            sock.bind(("127.0.0.1", 0))
            self.env["SPROUT_LISTEN"] = "127.0.0.1:%d" % sock.getsockname()[1]
        self.install("--no-start")
        self.addCleanup(subprocess.run, ["launchctl", "bootout", f"gui/{os.getuid()}/{AGENT}"], capture_output=True)
        self.cli("autostart", "enable")
        old = self.status()
        self.assertTrue(old["managed"])
        self.publish("0.2.0")
        self.cli("update")
        new = self.status()
        self.assertEqual(new["version"], "0.2.0")
        self.assertEqual(new["url"], old["url"])
        self.assertNotEqual(new["pid"], old["pid"])
        self.assertTrue(new["managed"] and new["ready"])

    def test_authenticated_upgrade(self):
        self.install("--no-start")
        self.publish("0.2.0")
        self.env["SPROUT_AUTH"] = "required"
        self.requests.clear()
        result = json.loads(self.cli("update", "--json", success=False))
        self.assertEqual(result["error"]["code"], "update_token_required")
        self.assertFalse(any("/0.2.0/" in path for path, _ in self.requests))
        (self.home / "access.sha256").write_text(hashlib.sha256(os.urandom(32)).hexdigest())
        (self.home / "access.sha256").chmod(0o600)
        self.cli("start")
        self.cli("update")
        self.check("0.2.0")
        base = self.status()["url"]
        client = urllib.request.build_opener(urllib.request.ProxyHandler({}))
        with client.open(urllib.request.Request(base + "/", headers={"Accept": "text/html"}), timeout=5) as page:
            self.assertIn(b"/_sprout/access", page.read())
        for path in ("/healthz", "/api/v1/server"):
            with self.assertRaises(urllib.error.HTTPError) as response:
                client.open(base + path, timeout=5)
            self.assertEqual(response.exception.code, 401)

    def test_failures(self):
        self.publish("0.1.0", bad=True)
        self.install(success=False)
        self.assertFalse(self.binary.exists())
        self.publish("0.1.0")
        self.install()
        original = (self.home / "config.yaml").read_bytes()
        for kind, code in (("hash", "verification_failed"), ("migration","migration_failed"),
                           ("space","no_space"), ("start","start_failed")):
            with self.subTest(kind=kind):
                self.publish("0.2.0", bad=kind == "hash")
                self.cli("update", success=False, FAIL_AT=kind)
                self.check("0.1.0")
                self.assertEqual((self.home / "config.yaml").read_bytes(), original)
                result = self.api()["lastResult"]["error"]
                self.assertEqual(result["code"], "update_" + code)
                if kind == "start":
                    self.assertIn("旧服务已恢复", result["error"])

    def test_crash_recovery(self):
        self.install()
        self.publish("0.2.0")
        for phase in ("downloaded", "reserved", "prepared", "stopped", "migrating", "migrated",
                      "replaced", "starting", "healthy", "restored", "committed"):
            with self.subTest(phase=phase):
                p = subprocess.run([self.binary, "update"], env={**self.env, "KILL_AT": phase,
                                   "FAIL_AT": "migration" if phase == "restored" else ""},
                                   timeout=80, capture_output=True)
                self.assertEqual(p.returncode, -signal.SIGKILL, (p.stdout, p.stderr))
                if phase in ("reserved", "downloaded"):
                    self.cli("restart")
                    wait_for(lambda: self.api().get("lastResult"))
                else:
                    self.cli("start")
                if phase == "committed":
                    self.check("0.2.0")
                else:
                    self.check("0.1.0")
                self.assertEqual(self.api()["lastResult"]["success"], phase == "committed")

    def test_auto_on_idle_restart(self):
        self.install("--version", "0.1.0")
        self.publish("0.2.0")
        self.assertEqual(self.api("POST", "/check")["state"], "available")
        self.assertEqual(self.api("PATCH", data={"mode": "auto"})["mode"], "auto")
        self.cli("restart")
        wait_for(lambda: (json.loads((self.home / "update.json").read_text()).get("lastResult") or {}).get("success"))
        self.check("0.2.0")
        self.assertEqual(self.api()["mode"], "auto")

    def test_wait_for_work(self):
        self.install()
        self.publish("0.2.0")
        with contextlib.closing(sqlite3.connect(self.db, isolation_level=None)) as db:
            db.create_function("utc_now", 0, lambda: "2026-01-01 00:00:00.000000000+00:00")
            db.execute("pragma foreign_keys=on")
            db.execute("insert into agents(agent_id,status) values('test','ready')")
            db.execute("insert into work_items(work_id,kind,status,agent_id,acceptance_seq) values('test','chat','running','test',1)")
            db.execute("insert into work_executions(work_id) values('test')")
            with subprocess.Popen([self.binary, "update"], env=self.env) as p:
                wait_for(lambda: self.api()["state"] == "waiting")
                time.sleep(.5)
                self.assertIsNone(p.poll())
                self.assertEqual(self.status()["version"], "0.1.0")
                db.execute("delete from work_executions where work_id='test'")
                db.execute("delete from work_items where work_id='test'")
                self.assertEqual(p.wait(timeout=60), 0)
        self.check("0.2.0")


if __name__ == "__main__":
    unittest.main(verbosity=2)
