import io
import json
import os
from pathlib import Path
import tempfile
import unittest
from contextlib import redirect_stdout
from unittest.mock import patch

import bench_claude as bench


class HookTimingTest(unittest.TestCase):
    def test_matches_steel_hooks_by_id_once(self):
        def entry(ms, **fields):
            return dict(timestamp=f"2026-12-22T00:00:00.{ms:03d}Z", **fields)

        def hook(ms, tool, command, **fields):
            return entry(ms, type="attachment", attachment=dict(
                type="hook_success", hookName="PreToolUse:Bash",
                toolUseID=tool, command=command), **fields)

        request = dict(model=bench.MODEL, output_config=dict(effort=bench.EFFORT))
        message = dict(id="m", usage={}, content=[
            dict(type="tool_use", name="Bash", id=tool) for tool in ("a", "b", "c")])
        http = "http://127.0.0.1:1234/hook/claude"
        events = [
            dict(type="api-request", params=request),
            entry(100, type="assistant", message=message),
            entry(110, type="assistant", message=message),
            hook(115, "a", "unrelated"),
            hook(120, "a", http, isSidechain=True),
            hook(129, "b", http),
            hook(130, "b", http),
            hook(670, "a", "node steel-hook.mjs pre claude"),
        ]
        with tempfile.TemporaryDirectory() as root, patch.dict(os.environ, CLAUDE_CONFIG_DIR=root):
            path = Path(root) / "projects" / "test" / "session.jsonl"
            path.parent.mkdir(parents=True)
            path.write_text("\n".join(map(json.dumps, events)), encoding="utf-8")
            result = bench.transcript("session")
        self.assertEqual(sorted(result["bash_pre_hook_ms"]), [29, 570])
        self.assertEqual(result["tool_calls"], 3)

    def test_report_uses_saved_samples_and_deduplicates_sessions(self):
        row = dict(session="s", model=bench.MODEL, effort=bench.EFFORT, task="ledger",
                   variant="http", passed=True, wall_s=15, api_s=10, output_tokens=100,
                   bash_pre_hook_ms=[30, 21])
        with tempfile.TemporaryDirectory() as root, redirect_stdout(io.StringIO()) as output:
            path = Path(root) / "results.jsonl"
            path.write_text(json.dumps(row), encoding="utf-8")
            bench.report([path, path])
        self.assertIn("http ledger 1 1 15.0 10.0 100.0 2 25.5", output.getvalue())
