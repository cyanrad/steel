import { applyTimelineEvent, restoreMessageParts, type ChatMessagePart } from './chatTimeline.ts';
import type { AgentStreamEvent } from './agentMeta.ts';

const eq = (actual: unknown, expected: unknown, label: string): void => {
  const a = JSON.stringify(actual);
  const e = JSON.stringify(expected);
  if (a !== e) throw new Error(`${label}: expected ${e}, got ${a}`);
};

const run = (events: AgentStreamEvent[]): ChatMessagePart[] =>
  events.reduce<ChatMessagePart[]>((parts, ev) => applyTimelineEvent(parts, ev), []);

// Interleaved Claude sequence: text -> tool -> text -> tool -> text
{
  const parts = run([
    { runId: 'r1', kind: 'text', partId: 'p1', delta: 'Let me check' },
    { runId: 'r1', kind: 'text', partId: 'p1', delta: ' the files:' },
    { runId: 'r1', kind: 'tool_start', partId: 'tool-10', stepIndex: 10, toolName: 'Bash', toolSummary: 'ls' },
    { runId: 'r1', kind: 'tool_done', partId: 'tool-10', stepIndex: 10, toolOutput: 'main.go' },
    { runId: 'r1', kind: 'text', partId: 'p2', delta: 'Now running tests:' },
    { runId: 'r1', kind: 'tool_start', partId: 'tool-20', stepIndex: 20, toolName: 'Bash', toolSummary: 'go test' },
    { runId: 'r1', kind: 'tool_done', partId: 'tool-20', stepIndex: 20, toolOutput: 'PASS', durationSeconds: 1.2 },
    { runId: 'r1', kind: 'text', partId: 'p3', delta: 'All done.' },
    { runId: 'r1', kind: 'done', delta: 'All done.' },
  ]);

  eq(
    parts.map((p) => p.kind),
    ['text', 'tool', 'text', 'tool', 'text'],
    'interleaved kinds',
  );
  eq(parts[0].text, 'Let me check the files:', 'first text block');
  eq(parts[1].tool?.name, 'Bash', 'first tool name');
  eq(parts[1].tool?.summary, 'ls', 'first tool summary');
  eq(parts[1].tool?.output, 'main.go', 'first tool output');
  eq(parts[1].tool?.status, 'done', 'first tool status');
  eq(parts[2].text, 'Now running tests:', 'second text block');
  eq(parts[3].tool?.durationSeconds, 1.2, 'second tool duration');
  eq(parts[4].text, 'All done.', 'final text block');
}

// Claude thinking summaries arrive in chunks before the checklist and tools.
{
  const parts = run([
    { runId: 'c', kind: 'thinking', partId: 'p1', delta: 'Checking ' },
    { runId: 'c', kind: 'thinking', partId: 'p1', delta: 'boundaries.' },
    { runId: 'c', kind: 'checklist', checklist: { items: [{ id: '1', text: 'Test', status: 'in_progress' }] } },
    { runId: 'c', kind: 'tool_start', stepIndex: 1, toolName: 'Bash', toolSummary: 'python -m pytest' },
    { runId: 'c', kind: 'tool_done', stepIndex: 1, toolOutput: '5 passed' },
    { runId: 'c', kind: 'checklist', checklist: { items: [{ id: '1', text: 'Test', status: 'completed' }] } },
    { runId: 'c', kind: 'text', partId: 'p2', delta: 'Fixed.' },
    { runId: 'c', kind: 'done', delta: 'Fixed.' },
  ]);
  eq(parts.map((p) => p.kind), ['thinking', 'checklist', 'tool', 'text'], 'Claude summary order');
  eq(parts[0].text, 'Checking boundaries.', 'summary chunks');
  eq(parts[1].checklist?.items[0].status, 'completed', 'checklist after tools');
  eq(parts[2].tool?.status, 'done', 'completed tool');
  eq(parts[3].text, 'Fixed.', 'single reply');
}

// Fallback final text when nothing was streamed as text
{
  const parts = run([
    { runId: 'r2', kind: 'tool_start', stepIndex: 1, toolName: 'Read', toolSummary: 'a.go' },
    { runId: 'r2', kind: 'done', delta: 'Final answer' },
  ]);
  eq(
    parts.map((p) => p.kind),
    ['tool', 'text'],
    'fallback kinds',
  );
  eq(parts[0].tool?.status, 'done', 'unfinished tool closed on done');
  eq(parts[1].text, 'Final answer', 'fallback final text');
}

// Restoring persisted parts_json preserves exact interleaved order
{
  const restored = restoreMessageParts(
    JSON.stringify([
      { id: 'p1', kind: 'thinking', text: 'planning...' },
      { id: 'p2', kind: 'text', text: 'First step:' },
      { id: 'tool-1', kind: 'tool', tool: { stepIndex: 1, name: 'Bash', summary: 'ls', output: 'ok', status: 'done' } },
      { id: 'p3', kind: 'text', text: 'Second step:' },
    ]),
    '[]',
    'First step:\n\nSecond step:',
    '',
  );
  eq(
    restored.map((p) => p.kind),
    ['thinking', 'text', 'tool', 'text'],
    'restored parts_json order',
  );
  eq(restored[1].text, 'First step:', 'restored first text');
  eq(restored[3].text, 'Second step:', 'restored second text');
}

// Legacy row fallback (empty parts_json)
{
  const restored = restoreMessageParts(
    '[]',
    JSON.stringify([{ stepIndex: 5, name: 'Read', summary: 'x.ts', output: 'hi', status: 'done' }]),
    'Legacy reply',
    'Legacy thought',
  );
  eq(
    restored.map((p) => p.kind),
    ['thinking', 'tool', 'text'],
    'legacy fallback order',
  );
  eq(restored[0].text, 'Legacy thought', 'legacy thinking');
  eq(restored[1].tool?.name, 'Read', 'legacy tool');
  eq(restored[2].text, 'Legacy reply', 'legacy text');
}

// Live checklist upsert + merge and interactive question lifecycle
{
  const parts = run([
    {
      runId: 'r3',
      kind: 'checklist',
      checklist: {
        items: [
          { id: '1', text: 'Inspect backend', status: 'in_progress' },
          { id: '2', text: 'Render UI', status: 'pending' },
        ],
      },
    },
    {
      runId: 'r3',
      kind: 'checklist',
      checklist: {
        merge: true,
        items: [
          { id: '1', text: 'Inspect backend', status: 'completed' },
          { id: '2', text: 'Render UI', status: 'in_progress' },
        ],
      },
    },
    {
      runId: 'r3',
      kind: 'question_request',
      question: {
        questionId: 'q-1',
        title: 'Choose layout',
        status: 'pending',
        questions: [{ id: 'layout', prompt: 'Which layout?' }],
      },
    },
    {
      runId: 'r3',
      kind: 'question_resolved',
      question: {
        questionId: 'q-1',
        status: 'answered',
        questions: [{ id: 'layout', prompt: 'Which layout?' }],
        answers: { layout: ['Compact'] },
      },
    },
    { runId: 'r3', kind: 'done', delta: 'Done!' },
  ]);

  eq(
    parts.map((p) => p.kind),
    ['checklist', 'question', 'text'],
    'checklist + question + text order',
  );
  eq(parts[0].checklist?.items[0].status, 'completed', 'merged checklist first item');
  eq(parts[0].checklist?.items[1].status, 'in_progress', 'merged checklist second item');
  eq(parts[1].question?.status, 'answered', 'resolved question status');
  eq(parts[1].question?.answers?.layout, ['Compact'], 'resolved question answers');

  // Round-trip restoreMessageParts preserves checklist and question cards
  const roundTripped = restoreMessageParts(JSON.stringify(parts), '[]', 'Done!', '');
  eq(
    roundTripped.map((p) => p.kind),
    ['checklist', 'question', 'text'],
    'round-tripped checklist + question order',
  );
  eq(roundTripped[0].checklist?.items.length, 2, 'round-tripped checklist count');
  eq(roundTripped[1].question?.title, 'Choose layout', 'round-tripped question title');
}

// Pending question transitions to skipped if run terminates before answering
{
  const parts = run([
    {
      runId: 'r4',
      kind: 'question_request',
      question: {
        questionId: 'q-stale',
        status: 'pending',
        questions: [{ id: 'confirm', prompt: 'Proceed?' }],
      },
    },
    { runId: 'r4', kind: 'error', error: 'Stopped' },
  ]);
  eq(parts[0].question?.status, 'skipped', 'pending question skipped on error');
}

console.log('chatTimeline tests passed');
