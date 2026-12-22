# Claude Code performance comparison

## Sonnet 5.6 at medium effort, 22 December 2026

The final Steel launcher averaged **61.4 seconds and 5,535 output tokens**
across the two main tasks. That is 20% less wall time and 30% fewer output
tokens than the old launcher. T3 was 2.5 seconds faster on Ledger. Steel was
17.2 seconds faster on Tasklite. Both differences include tool execution.

| Task | Launcher | Wall (s) | Transcript span (s) | API (s) | Output tokens | Tools | Runs passing all checks |
|---|---|---:|---:|---:|---:|---:|---:|
| Ledger | Steel before | 60.2 | 55.9 | 43.8 | 7,297 | 19.5 | 2/2 |
| Ledger | T3 | 56.2 | 50.1 | ~34.4 | 5,598 | 3.7 | 3/3 |
| Ledger | Steel after | 58.7 | 53.5 | 34.6 | 5,304 | 5.7 | 3/3 |
| Tasklite | Steel before | 92.8 | 88.0 | 48.7 | 8,469 | 5.5 | 0/2 |
| Tasklite | T3 | 81.2 | 74.5 | ~38.4 | 6,722 | 3.0 | 1/3 |
| Tasklite | Steel after | 64.0 | 58.9 | 33.5 | 5,766 | 2.7 | 3/3 |

Steel after and T3 averaged 1,223 and 1,204 thinking tokens respectively.
The final difference in output came from non-thinking tokens. The first
two comparisons averaged 64.8 seconds for Steel and 64.3 seconds for T3.
The last sequential runs widened that gap in Steel's favor. T3 spent about
48 seconds in two shell calls during its last Tasklite run. These numbers do
not establish a general speed advantage across repositories.

The Windows comparison used Claude Code 2.1.340, the original Ledger and
Tasklite fixtures and fresh Git repositories. Each transcript confirmed
`claude-sonnet-5-6` and medium effort. The hidden tests were copied into
the repository only after each run. All timing excludes the external pytest run.

Steel used the production argument builder, loopback MCP bridge and file lock
coordinator. The launcher ran with Git Bash's PATH order. The benchmark skips
the desktop UI and background title generation. T3 ran via a temporary local
`t3 serve --no-browser` environment and `t3 thread start --wait --json` with
`--provider claudeAgent --model claude-sonnet-5-6 --option effort=medium`.
The user tasks were identical. Each product added its own instructions.

The first two runs per task for each configuration were interleaved and
sometimes overlapped. The first final Steel run on each task overlapped a Go
build. The third comparison ran sequentially with the build idle, in order
Steel Ledger, T3 Ledger, T3 Tasklite, Steel Tasklite. These are small samples.
Treat wall time as approximate, particularly when other work was running.

The API column uses Steel's `result.duration_api_ms`. T3's persistent threads
did not consistently write a final cost record, so its estimate sums time from each API
request to the last assistant block with that response ID. Output tokens
come from the result event on Steel and distinct assistant message IDs on
T3. The transcript span excludes launcher overhead on both sides. The
Ledger fixture has 11 hidden tests and Tasklite has 28. The first Steel
Ledger batch was scored on hidden tests alone. Final Steel and T3 runs also
ran the project tests. Every final Steel run passed both suites.

### Where the large speedup appears

Steel's check before a Bash command got **19.8× faster** by median elapsed
time. The old hook started Node for each check. Claude now posts directly
to Steel's local coordinator. See `prepareProviderMCP` in
[`mcp_config.go`](../internal/agent/mcp_config.go) and `handleClaudeHook` in
[`coordinator.go`](../internal/agent/coordinator.go).

| Task | Node hook (`bash`) | HTTP hook (`http`) | Speedup |
|---|---:|---:|---:|
| Ledger | 568 ms (7 calls) | 26 ms (8 calls) | 21.8× |
| Tasklite | 579 ms (9 calls) | 31 ms (7 calls) | 18.7× |
| Pooled | 574.5 ms (16 calls) | 29 ms (15 calls) | 19.8× |

Both variants used Git Bash, the same prompt and two runs per task. Each
sample starts at the first assistant Bash tool request and ends at the
matching Steel `PreToolUse:Bash` success record, paired by tool-use ID.
This includes Claude's scheduling delay and excludes command execution.
HTTP records omit `durationMs`, so both variants use transcript timestamps.
Samples from the same session are correlated. The pooled median includes
a 10.3-second delay in one Node run.

The hook change alone showed **no overall speedup**. Mean wall time went
from 74.44 to 76.08 seconds, mean API time from 43.98 to 45.63 seconds and
mean output from 7,464 to 7,660 tokens. Both variants passed 2 of 4 runs.
The final Steel configuration includes separate prompt changes. It averaged
61.35 seconds, including 34.06 API seconds, and passed 6 of 6 runs.

Run `python scripts/bench_claude.py --report ledger.jsonl tasklite.jsonl`
on the outputs from the reproduction commands below. The report runs offline.
It reads saved samples or recovers them from local Claude transcripts for
older results. The original comparison on this machine is available with
`python scripts/bench_claude.py --report build/bin/sonnet-comparison.csv`.
That local CSV and the transcripts are outside version control. A dash means
no matching hooks were observed.

### Changes tested

* Git Bash discovery alone reduced Ledger's average tool calls from 19.5
  to 3.5, but elapsed time increased from 60.2 to 63.8 seconds. On Tasklite,
  output increased from 8,469 to 8,878 tokens. Shell selection alone did
  not close the gap.
* Steel now sends Claude hook events to its loopback coordinator through
  [HTTP hooks](https://code.claude.com/docs/en/hooks#http-hook-fields).
  This removes two process launches per guarded tool call. The pre-hook
  blocks on failure. Success and failure callbacks release shell barriers.
  Direct hooks alone did not yield a consistent end-to-end improvement.
* With Bash and direct hooks, asking for focused patches, concise regression
  tests and brief reporting brought the two-task mean to 56.9 seconds and
  5,567 tokens. Both Tasklite trials still missed the uppercase relative
  date case. The final instruction adds consistent treatment of equivalent
  inputs. It applies only to Sonnet 5.6 at medium effort. No hidden cases or
  fixture names appear in the instruction. The feature fixture informed this
  tuning, so it is not a holdout for generalization.
* In two Booking trials per variant, explicit adaptive and summarized thinking
  averaged 15.1 API seconds and 2,198 output tokens against 14.6 seconds
  and 2,139 tokens by default. Short anti-deliberation guidance averaged
  15.1 seconds and 2,104 tokens. Neither improved both metrics. All six
  passed. Live resume and fork checks recovered the original context and
  returned the expected session IDs.

## What the original runs measured

The Ledger bug fix and Tasklite feature each ran twice per app on Windows with
Claude Code 2.1.340, `claude-opus-5-5`, high effort and adaptive thinking. Each
pair had the same task text. The wrappers, tools and shell differed. Rerunning
the hidden tests on fresh copies of all eight results gave 11/11 on Ledger and
28/28 on Tasklite for every run.

| Task | App | User to last assistant (s) | API (s) | Output tokens | Thinking tokens | API calls | Tool calls |
|---|---|---:|---:|---:|---:|---:|---:|
| Ledger | Steel | 103.2 | 92.7 | 11,176.5 | 2,206 | 10.5 | 26.5 |
| Ledger | T3 | 72.6 | 59.0 | 7,089.5 | 1,336 | 7 | 6 |
| Tasklite | Steel | 141.2 | 109.7 | 13,958 | 1,736.5 | 12.5 | 18.5 |
| Tasklite | T3 | 114.5 | 85.6 | 10,871.5 | 1,243 | 8.5 | 9 |

Claude generated about 124 output tokens per API second in both apps. The
average difference of 3,587 output tokens accounts for about 29 API seconds.
The first request actually carried more context in T3 on average (47,154 vs
38,585 tokens).

| Average output per run | Steel | T3 |
|---|---:|---:|
| Non-thinking output in responses containing tool calls | 9,726.25 | 6,875.75 |
| Thinking | 1,971.25 | 1,289.5 |
| Non-thinking output in responses without tools | 869.75 | 810.25 |
| Remaining session usage | 0 | 5 |

Count usage once per assistant message ID. Claude repeats it across content
blocks in the transcript. Summing every block inflates Ledger thinking from
2,206 to 6,566 tokens for Steel and from 1,336 to 3,601 for T3. The deduplicated
thinking totals agree with the final `cost-state.modelUsage` for Opus. API
time comes from `totalAPIDuration`. Tool responses include any accompanying
prose. The transcript gives no exact per-argument token count.

Both system prompts already included the same instruction to act once the
model had enough information. Steel used thinking display `updates` and T3
used `summarized`. The original Steel prompt added 4,255 characters including
native-edit, file-context and checklist rules. T3 added 107 characters to the
user message. On Ledger, Steel averaged 8.5 reads, 8.5 edits and 4.5 Steel MCP
calls. T3 used six Bash calls on average, including batched reads and edits.
The current checkout has already removed most of that Steel prompt for solo
work. A separate later Ledger run with a 111-character prefix still used
PowerShell, took 89.9 API seconds, produced 10,692 tokens and passed 11/11.
It has no paired T3 run and is excluded from the table.

## Isolating the Windows shell

The original harness started Steel from Git Bash. That shell prepended
`Git/mingw64/bin` ahead of `Git/cmd` on this machine. With that order Claude
exposed only PowerShell. With the ordinary Windows order it exposed Bash.
Setting `CLAUDE_CODE_GIT_BASH_PATH` to the installation's `Git/bin/bash.exe`
restored Bash in two of two local probes with the Steel bridge connected. The
two controls both exposed PowerShell. These probes stopped at initialization
using a local HTTP stub and measured no generation. The live Sonnet comparison
above measured shell selection separately.

From the repository root, run the following with a signed-in Claude CLI,
Go, Node, Git for Windows and Python with pytest. These commands spend quota
and run Claude with Steel's permission bypass in disposable working copies.
Use trusted fixtures. Replace `$fixture` with the original benchmark directory
containing `src/ledger`, `hidden/ledger` and `prompt_ledger.md`, and the
equivalent Tasklite files.

```powershell
python scripts/bench_claude.py --fixture $fixture --task ledger --git-bash-parent --variants legacy bash http steel --runs 2 --output ledger.jsonl
python scripts/bench_claude.py --fixture $fixture --task tasklite --git-bash-parent --variants legacy bash http steel --runs 2 --output tasklite.jsonl
```

For the built-in fixture, run `python scripts/bench_claude.py --variants steel baseline adaptive guidance --sessions --output booking.jsonl`.
The default test includes the Steel bridge and hooks. The optional session
checks run after timing the first task. Verify actual shell selection in
`shells` and `tools` before comparing speed. Keep concurrency locks in place.

## GPT-6 Luna cross-check

Four isolated Codex CLI runs at high effort used the same Ledger task,
Steel's capability prefix and no live MCP bridge. The only prompt change
was “Batch independent reads and checks. Keep edits focused, avoid rewriting
unchanged code, and verify the result.” Baseline, guidance, guidance, baseline
took 83.96, 86.29, 114.96 and 95.91 seconds and used 2,407, 2,860, 3,469 and
2,779 output tokens respectively. All passed the public and hidden tests.
Each stream also contained two error items whose details were not retained.
This small sample gives no reason to ship the guidance. It does not measure
the Claude shell effect.
