"""Create a private smoke instance without inheriting application credentials."""

import contextlib
import os
from pathlib import Path
import shutil
import tempfile


@contextlib.contextmanager
def isolated_instance(binary):
    # Keep Unix socket paths short on macOS. An explicit test parent may be used
    # by acceptance; every invocation still owns a fresh child directory.
    parent = os.environ.get("SPROUT_TEST_INSTANCE_ROOT", "/tmp")
    with tempfile.TemporaryDirectory(prefix="sprout-qa-", dir=parent) as directory:
        root = Path(directory).resolve()
        for name in ("deploy", "cache", "workspace", "state", "account", "tmp"):
            (root / name).mkdir(mode=0o700)
        target = root / "deploy" / "sprout"
        shutil.copy2(binary, target)
        env = {
            "PATH": os.defpath,
            "HOME": str(root / "account"),
            "TMPDIR": str(root / "tmp"),
            "SPROUT_CACHE_DIR": str(root / "cache"),
            "SPROUT_WORKSPACE_DIR": str(root / "workspace"),
            "SPROUT_HOME": str(root / "state"),
            "SPROUT_DATABASE_PATH": str(root / "state" / "sprout.db"),
            "SPROUT_LISTEN": "127.0.0.1:0",
        }
        yield str(target), env


def work_snapshot(env, session_id):
    """Read hidden job state from the isolated smoke-test database.

    This is a test oracle for hidden background jobs. Client-visible behavior
    continues to be checked through HTTP messages, Activity and SSE.
    """
    import json
    import sqlite3
    database = Path(env['SPROUT_DATABASE_PATH'])
    with sqlite3.connect(database.as_uri() + '?mode=ro', uri=True) as connection:
        rows = connection.execute('''SELECT metadata_json,status,terminal_detail,terminal_reason
            FROM work_items WHERE json_extract(metadata_json,'$.sessionId')=?''', (session_id,)).fetchall()
    return [{**json.loads(meta), 'state': status, 'result': result or '', 'error': error or ''}
            for meta, status, result, error in rows]


def configure_model(env, port, name):
    import json
    provider = {"protocol": "chat_completions", "base_url": f"http://127.0.0.1:{port}/v1",
                "models": [{"name": name, "inputs": ["text"], "force_tool": True}]}
    env["SPROUT_MODEL_PROVIDERS"] = json.dumps({"fixture": provider})
    env["SPROUT_ROLES"] = json.dumps({
        role: {"provider": "fixture", "model": name}
        for role in ("main", "background", "summary")
    })
