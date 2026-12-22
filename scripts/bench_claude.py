"""Run real, permission-bypassing Claude Code sessions on a disposable Python repo.

python scripts/bench_claude.py --runs 2 --output results.jsonl --sessions
python scripts/bench_claude.py --report results.jsonl  # offline, no CLI calls
Requires Go, Git, a signed-in Claude CLI and python -m pytest. Uses account quota.
Default runs include Steel's MCP server and hooks. --standalone omits them.
Each JSONL row is one fresh repo. Wall time excludes setup and hidden pytest.
For Windows use --git-bash-parent --variants legacy bash http steel to compare
the old launcher, Git Bash fix, HTTP hooks and the complete production launcher.
--fixture DIR expects src/, hidden/ and prompt_<task>.md in the original benchmark layout.
"""
import argparse
from collections import Counter, defaultdict
import csv
from datetime import datetime
import json
import os
from pathlib import Path
import re
import shutil
from statistics import mean, median
import subprocess
import sys
import tempfile

MODEL = "claude-sonnet-5-6"
EFFORT = "medium"
PREFIX = "Disabled: #Computer (desktop control). If needed, call request_tool once and stop for approval. Never bypass.\n\n"
PROMPT = """Fix four bugs in the booking library. Adjacent half-open bookings must not
overlap. Free slots must account for nested bookings and stay inside the
requested window. Room names are unique ignoring surrounding whitespace and
case, keeping the first trimmed spelling in input order. Bill each started
15-minute interval, including a partial final interval, and zero for zero
minutes. Add regression tests and run python -m pytest. Keep the API intact."""
GUIDANCE = ("Act once you have enough information. Avoid revisiting settled facts "
            "or decisions and narrating unused options. Verify the result.")
FLAGS = {
    "steel": [],
    "legacy": [],
    "http": [],
    "baseline": [],
    "adaptive": ["--thinking=adaptive", "--thinking-display=summarized"],
    "guidance": ["--append-system-prompt", GUIDANCE],
    "bash": [],
}

SOURCE = """def overlaps(a, b):
    return a[0] <= b[1] and b[0] <= a[1]


def free_slots(start, end, bookings):
    cursor = start
    slots = []
    for left, right in sorted(bookings):
        if cursor < left:
            slots.append((cursor, left))
        cursor = right
    if cursor < end:
        slots.append((cursor, end))
    return slots


def rooms(names):
    return sorted(set(names))


def charge(minutes, rate):
    return minutes // 15 * rate
"""
PUBLIC = """from booking import *


def test_basic():
    assert overlaps((1, 4), (2, 5))
    assert free_slots(0, 8, [(1, 3)]) == [(0, 1), (3, 8)]
    assert rooms(["A", "A"]) == ["A"]
    assert charge(30, 5) == 10
"""
HIDDEN = """from booking import *


def test_edges():
    assert not overlaps((1, 4), (4, 9))
    assert not overlaps((4, 9), (1, 4))
    assert overlaps((0, 6), (1, 2))


def test_nested():
    assert free_slots(2, 14, [(5, 6), (3, 10), (10, 12)]) == [(2, 3), (12, 14)]


def test_window():
    assert free_slots(2, 10, [(-5, 0), (13, 14)]) == [(2, 10)]
    assert free_slots(2, 10, [(0, 3), (7, 12)]) == [(3, 7)]
    assert free_slots(2, 10, [(0, 20)]) == []


def test_rooms():
    assert rooms([" Z ", "a", "z", " A ", "B"]) == ["Z", "a", "B"]
    assert rooms([]) == []


def test_charge():
    assert [charge(m, 7) for m in (0, 1, 14, 15, 16, 30, 31)] == [0, 7, 7, 7, 14, 14, 21]
"""


def bash_pre_hook_ms(starts, hooks):
    # HTTP hooks omit durationMs. Use the same two timestamps for both
    # transports, including any time Claude spends scheduling the hook.
    samples = []
    for tool_id, end in hooks.items():
        if tool_id in starts:
            start = datetime.fromisoformat(starts[tool_id].replace("Z", "+00:00"))
            stop = datetime.fromisoformat(end.replace("Z", "+00:00"))
            if stop >= start:
                samples.append(round((stop - start).total_seconds() * 1000))
    return samples


def transcript(session, cwd=None):
    projects = Path(os.getenv("CLAUDE_CONFIG_DIR", Path.home() / ".claude")) / "projects"
    path = None
    if cwd is not None:
        slug = re.sub("[^a-zA-Z0-9]", "-", str(cwd))
        path = projects / slug / f"{session}.jsonl"
    if path is None or not path.exists():  # Windows may expand a short directory name.
        path, = projects.glob(f"*/{session}.jsonl")
    # Each block of a multi-tool response may repeat the same API message ID.
    calls, tools, requests, tool_messages = {}, {}, [], set()
    bash_starts, hooks = {}, {}
    for line in path.read_text(encoding="utf-8").splitlines():
        entry = json.loads(line)
        if entry.get("isSidechain"):
            continue
        hook = entry.get("attachment", {})
        if (hook.get("type") == "hook_success" and hook.get("hookName") == "PreToolUse:Bash"
                and entry.get("timestamp")):
            command = hook.get("command", "")
            if "steel-hook.mjs" in command or command.endswith("/hook/claude"):
                hooks.setdefault(hook["toolUseID"], entry["timestamp"])
        if entry["type"] == "api-request":
            requests.append(entry["params"])
        if entry["type"] != "assistant":
            continue
        msg = entry["message"]
        calls[msg["id"]] = msg["usage"]
        for block in msg["content"]:
            if block["type"] == "tool_use":
                tools[block["id"]] = block["name"]
                tool_messages.add(msg["id"])
                if block["name"] == "Bash" and entry.get("timestamp"):
                    bash_starts.setdefault(block["id"], entry["timestamp"])
    if not calls or not requests:
        raise ValueError("Incomplete Claude transcript, cannot verify model and effort")
    for req in requests:
        if req["model"] != MODEL or req["output_config"]["effort"] != EFFORT:
            raise ValueError("Claude changed the requested model or effort")
    # Attribute non-thinking output to whole responses, including any accompanying
    # text. The API does not give a separate token count for each tool argument.
    thinking = {mid: (u.get("output_tokens_details") or {}).get("thinking_tokens")
                for mid, u in calls.items()}
    known = bool(calls) and None not in thinking.values()
    return dict(api_calls=len(calls), tool_calls=len(tools),
                tools=Counter(tools.values()),
                bash_pre_hook_ms=bash_pre_hook_ms(bash_starts, hooks),
                thinking=requests[0].get("thinking") if requests else None,
                thinking_tokens=sum(thinking.values()) if known else None,
                tool_turn_output=sum(calls[mid]["output_tokens"] - thinking[mid]
                                     for mid in tool_messages) if known else None,
                text_turn_output=sum(calls[mid]["output_tokens"] - thinking[mid]
                                     for mid in calls.keys() - tool_messages) if known else None)


def report(paths):
    """Re-read local transcripts to include timings in older benchmark results."""
    groups = defaultdict(list)
    seen = set()
    for path in paths:
        with path.open(encoding="utf-8-sig") as f:
            rows = csv.DictReader(f) if path.suffix.lower() == ".csv" else map(json.loads, f)
            for row in rows:
                session = row["session"]
                if session in seen:
                    continue
                seen.add(session)
                if (row["model"], row["effort"]) != (MODEL, EFFORT):
                    raise ValueError(f"Cannot mix models or effort levels in {path}")
                samples = row.get("bash_pre_hook_ms")
                if not isinstance(samples, list):
                    samples = transcript(session)["bash_pre_hook_ms"]
                groups[row["variant"], row["task"]].append((row, samples))
                groups[row["variant"], "all"].append((row, samples))
    print("variant task runs passed mean_wall_s mean_api_s mean_output_tokens bash_hooks median_pre_ms")
    for (variant, task), runs in sorted(groups.items()):
        samples = [ms for _, times in runs for ms in times]
        passed = sum(str(row["passed"]).lower() == "true" for row, _ in runs)
        averages = [round(mean(float(row[key]) for row, _ in runs), 2)
                    for key in ("wall_s", "api_s", "output_tokens")]
        print(variant, task, len(runs), passed, *averages, len(samples),
              median(samples) if samples else "-")


def git_bash():
    # Git Bash prepends Git/mingw64/bin, while a regular Windows shell
    # usually resolves Git/cmd/git.exe. Never use the System32 WSL shim.
    git = shutil.which("git")
    if not git:
        raise RuntimeError("Git is required")
    root = Path(git).resolve().parent.parent
    if root.name.lower() in ("mingw32", "mingw64", "usr"):
        root = root.parent
    bash = root / "bin" / "bash.exe"
    if not bash.is_file():
        raise RuntimeError(f"Missing Git Bash: {bash}")
    return bash


def invoke(helper, variant, cwd, options, prompt, **session):
    env = dict(os.environ, STEEL_CLAUDE_BENCH="1")
    if options.git_bash_parent:
        root = git_bash().parent.parent
        env["PATH"] = os.pathsep.join([str(root / "mingw64/bin"), str(root / "usr/bin"), env["PATH"]])
    if variant == "bash":
        env["CLAUDE_CODE_GIT_BASH_PATH"] = str(git_bash())
    args = [helper, "-test.run=^TestClaudeBenchmarkCLI$"]
    config = dict(prompt=prompt, model=MODEL, effort=EFFORT, flags=FLAGS[variant],
                  variant=variant, standalone=options.standalone, **session)
    proc = subprocess.run(args, cwd=cwd, env=env, input=json.dumps(config).encode(),
                          capture_output=True, timeout=320)
    events = [json.loads(line) for line in proc.stdout.splitlines() if line.startswith(b"{")]
    result = next((e for e in events if e["type"] == "result"), {})
    if proc.returncode or not result or result["is_error"]:
        errors = [line for line in proc.stdout.splitlines() if not line.startswith(b"{")]
        raise RuntimeError(result.get("result") or (proc.stderr + b"\n".join(errors)).decode(errors="replace"))
    init = next(e for e in events if e.get("subtype") == "init")
    if init["model"] != MODEL:
        raise ValueError(f"Unexpected model {init['model']}")
    return init, result, next(e for e in events if e["type"] == "steel_bench")


def check_sessions(helper, variant, cwd, options, session, point):
    prompt = "Without using tools, reply with just the number of minutes per billing interval from the original task."
    for mode in (dict(resume=session), dict(fork=session, at=point)):
        _, result, _ = invoke(helper, variant, cwd, options, prompt, **mode)
        if (not result.get("session_id") or ("resume" in mode) != (session == result["session_id"])
                or not re.search(r"\b15\b", result["result"])):
            raise RuntimeError(f"Session identity or context lost on {mode}")
    print("Resume and fork verified", file=sys.stderr)


def run(helper, variant, cwd, options):
    prompt = PROMPT
    if options.fixture:
        prompt = (options.fixture / f"prompt_{options.task}.md").read_text(encoding="utf-8").strip()
    init, result, meta = invoke(helper, variant, cwd, options, PREFIX + prompt)
    session = result["session_id"]
    stats = transcript(session, cwd)
    # Materialize acceptance tests only once the CLI has exited.
    if options.fixture:
        shutil.copytree(options.fixture / "hidden" / options.task, cwd / "_hidden", ignore=shutil.ignore_patterns("__pycache__"))
        target = "_hidden"
    else:
        (cwd / "test_hidden.py").write_text(HIDDEN)
        target = "test_hidden.py"
    tests = subprocess.run([sys.executable, "-m", "pytest", "-q", target,
                            "tests" if options.fixture else "test_booking.py"],
                           cwd=cwd, capture_output=True, timeout=90)
    report = tests.stdout.decode(errors="replace").strip()
    if tests.returncode:
        print(report, tests.stderr.decode(errors="replace"), file=sys.stderr)
    row = dict(variant=variant, session=session, model=init["model"], effort=EFFORT, wall_s=round(meta["wall_s"], 3),
               api_s=result["duration_api_ms"] / 1000, output_tokens=result["usage"]["output_tokens"],
               bridge=not options.standalone, task=options.task, git_bash_parent=options.git_bash_parent, **stats,
               shells=[t for t in init["tools"] if t in ("Bash", "PowerShell")],
               events=meta["events"],
               passed=tests.returncode == 0, tests=report.splitlines()[-1] if report else "",
               failures=re.findall(r"^FAILED (\S+)", report, re.MULTILINE))
    print(json.dumps(row), flush=True)
    with options.output.open("a", encoding="utf-8") as f:
        print(json.dumps(row), file=f)
    if options.sessions:
        check_sessions(helper, variant, cwd, options, session, meta["point"])
        options.sessions = False
    return row["passed"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runs", type=int, default=2)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--output", type=Path)
    mode.add_argument("--report", type=Path, nargs="+", help="analyze local JSONL or CSV results offline")
    defaults = ["baseline", "adaptive", "guidance", "steel"]
    parser.add_argument("--variants", nargs="+", choices=FLAGS, default=defaults)
    parser.add_argument("--standalone", action="store_true", help="omit Steel MCP and hooks")
    parser.add_argument("--git-bash-parent", action="store_true", help="reproduce Git Bash's Windows PATH order")
    parser.add_argument("--fixture", type=Path, help="original Ledger and Tasklite benchmark directory")
    parser.add_argument("--task", choices=("booking", "ledger", "tasklite"), default="booking")
    parser.add_argument("--sessions", action="store_true", help="also test resume and fork on the first run")
    options = parser.parse_args()
    if options.report:
        report(options.report)
        return 0
    if options.runs < 1:
        parser.error("--runs must be positive")
    if bool(options.fixture) != (options.task != "booking"):
        parser.error("use --fixture with --task ledger or --task tasklite")
    if options.fixture and options.sessions:
        parser.error("--sessions uses the built-in booking task")
    if options.git_bash_parent and os.name != "nt":
        parser.error("--git-bash-parent requires Windows")
    if options.git_bash_parent and os.environ.get("CLAUDE_CODE_GIT_BASH_PATH"):
        parser.error("an inherited CLAUDE_CODE_GIT_BASH_PATH would override the baseline")
    options.output.parent.mkdir(parents=True, exist_ok=True)
    passed = True
    with tempfile.TemporaryDirectory(prefix="steel-bench-") as temp:
        helper = Path(temp) / "agent.test.exe"
        subprocess.run(["go", "test", "-c", "-o", helper, "./internal/agent"],
                       cwd=Path(__file__).resolve().parents[1], check=True)
        seed = Path(temp) / "seed"
        if options.fixture:
            shutil.copytree(options.fixture / "src" / options.task, seed,
                            ignore=shutil.ignore_patterns(".git", ".pytest_cache", "__pycache__"))
        else:
            seed.mkdir()
            (seed / "booking.py").write_text(SOURCE)
            (seed / "test_booking.py").write_text(PUBLIC)
        subprocess.run(["git", "init", "-q"], cwd=seed, check=True)
        subprocess.run(["git", "add", "."], cwd=seed, check=True)
        for i in range(options.runs):
            variants = options.variants
            for name in variants if i % 2 == 0 else reversed(variants):
                cwd = shutil.copytree(seed, Path(temp) / f"run-{i}-{name}")
                passed &= run(helper, name, cwd, options)
    return 0 if passed else 1


if __name__ == "__main__":
    sys.exit(main())
