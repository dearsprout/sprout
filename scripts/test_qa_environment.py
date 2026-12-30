"""Regression checks for test isolation and single executable deployment."""

import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import patch

from qa_environment import isolated_instance


class IsolationTest(unittest.TestCase):
    def test_binary_path_and_environment_preserve_instance_data(self):
        with tempfile.TemporaryDirectory() as directory:
            binary = Path(directory) / "stub"
            binary.write_text('#!/bin/sh\nprintf "%s\\n" "release-one:$*"\n')
            binary.chmod(0o700)
            poison = {
                "SPROUT_HOME": "/must-not-touch",
                "SPROUT_DATABASE_URL": "production",
                "SPROUT_CONNECTORS_TOKEN": "sentinel",
                "OPENAI_API_KEY": "sentinel",
                "HTTP_PROXY": "http://must-not-use",
                "PGSERVICE": "production",
                "NODE_OPTIONS": "sentinel",
            }
            with patch.dict(os.environ, poison):
                with isolated_instance(binary) as (binary_path, env):
                    self.assertEqual(env["SPROUT_DATABASE_PATH"], str(Path(env["SPROUT_HOME"]) / "sprout.db"))
                    for key in poison.keys() - {"SPROUT_HOME"}:
                        self.assertNotIn(key, env)
                    roots = [Path(env[name]) for name in ("SPROUT_CACHE_DIR", "SPROUT_HOME", "SPROUT_WORKSPACE_DIR")]
                    self.assertEqual(len(set(roots)), 3)
                    state = roots[1] / "keep-state"
                    workspace = roots[2] / "keep-work"
                    state.write_text("state")
                    workspace.write_text("work")

                    def invoke(args, **overrides):
                        return subprocess.run([binary_path, *args], env={**env, **overrides}, cwd="/",
                                              text=True, capture_output=True, timeout=5)

                    self.assertEqual(invoke([]).stdout, "release-one:\n")
                    self.assertEqual(invoke(["status"]).stdout, "release-one:status\n")
                    self.assertEqual(list(roots[0].iterdir()), [])
                    self.assertEqual(list(Path(binary_path).parent.iterdir()), [Path(binary_path)])
                    Path(binary_path).write_text('#!/bin/sh\nprintf "%s\\n" "release-two:$*"\n')
                    self.assertEqual(invoke(["status"]).stdout, "release-two:status\n")
                    self.assertEqual(state.read_text(), "state")
                    self.assertEqual(workspace.read_text(), "work")
                    instance = roots[0].parent
                self.assertFalse(instance.exists())


if __name__ == "__main__":
    unittest.main()
