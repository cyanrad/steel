import {
  computeWordDiffRanges,
  highlightCodeLines,
  highlightHunkLines,
  splitHighlightedHtmlLines,
  wrapHtmlRanges,
} from './codeHighlight.ts';

const ok = (cond: boolean, label: string): void => {
  if (!cond) throw new Error(`Assertion failed: ${label}`);
};

const stripTags = (html: string): string =>
  html
    .replace(/<[^>]+>/g, '')
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&#x27;/g, "'")
    .replace(/&amp;/g, '&');

// 1. splitHighlightedHtmlLines balances nested spans across newlines.
{
  const input = '<span class="hljs-comment">/* line 1\nline 2\nline 3 */</span>';
  const lines = splitHighlightedHtmlLines(input);
  ok(lines.length === 3, 'splits into 3 lines');
  ok(lines[0] === '<span class="hljs-comment">/* line 1</span>', 'closes open span on line 1');
  ok(lines[1] === '<span class="hljs-comment">line 2</span>', 'reopens and closes span on line 2');
  ok(lines[2] === '<span class="hljs-comment">line 3 */</span>', 'reopens span on line 3');
}

// 2. Highlights SQL, TypeScript, and Go code lines with hljs token spans.
{
  const sqlLines = highlightCodeLines(
    "SELECT 'car_task' :: VARCHAR(100) AS source_entity\nFROM dev_modl.fact_table -- comment",
    'layers/modl/facts/fact_car_non_transaction_streams.sql',
  );
  ok(sqlLines.length === 2, 'sql returns 2 lines');
  ok(sqlLines[0].includes('hljs-keyword'), 'sql keywords highlighted');
  ok(sqlLines[0].includes('hljs-string'), 'sql string highlighted');
  ok(sqlLines[1].includes('hljs-comment'), 'sql comment highlighted');

  const tsLines = highlightCodeLines('const total: number = 42;\n/* multi\nline */', 'src/app.ts');
  ok(tsLines.length === 3, 'ts returns 3 lines');
  ok(tsLines[0].includes('hljs-keyword'), 'ts keyword highlighted');
  ok(tsLines[1].includes('hljs-comment') && tsLines[2].includes('hljs-comment'), 'multi-line comment preserved across lines');
}

// 3. Unknown file extension safely escapes HTML without throwing.
{
  const plain = highlightCodeLines('<script>alert("x")</script>', 'notes.unknownext');
  ok(plain.length === 1, 'unknown ext returns 1 line');
  ok(!plain[0].includes('<script>'), 'raw HTML escaped');
  ok(plain[0].includes('&lt;script&gt;'), 'escaped entity present');
}

// 4. wrapHtmlRanges wraps visible text ranges cleanly across span and entity boundaries.
{
  const html = '<span class="hljs-keyword">const</span> a &lt; <span class="hljs-number">10</span>';
  // Plain text: "const a < 10" -> indices 6..12 are "a < 10"
  const wrapped = wrapHtmlRanges(html, [{ start: 6, end: 12 }], 'diff-word-add');
  ok(wrapped.includes('<mark class="diff-word-add">a &lt; </mark>'), 'marks text & entity outside span');
  ok(wrapped.includes('<span class="hljs-number"><mark class="diff-word-add">10</mark></span>'), 'reopens mark cleanly inside span');
  ok(stripTags(wrapped) === 'const a < 10', 'visible text unchanged after wrapping');
}

// 5. computeWordDiffRanges highlights changed tokens on similar lines and skips unrelated lines.
{
  const similar = computeWordDiffRanges(
    '    fcl.time_created_local :: DATE AS date_nk,',
    '    fcl.date_crm_lead_created_nk :: DATE AS date_nk,',
  );
  ok(similar.oldRanges.length === 1, 'old line marks changed identifier');
  ok(similar.newRanges.length === 1, 'new line marks changed identifier');
  ok(
    '    fcl.time_created_local :: DATE AS date_nk,'.slice(similar.oldRanges[0].start, similar.oldRanges[0].end) ===
      'time_created_local',
    'exact old token range',
  );
  ok(
    '    fcl.date_crm_lead_created_nk :: DATE AS date_nk,'.slice(similar.newRanges[0].start, similar.newRanges[0].end) ===
      'date_crm_lead_created_nk',
    'exact new token range',
  );

  const unrelated = computeWordDiffRanges('return null;', 'for (let i = 0; i < items.length; i++) {');
  ok(unrelated.oldRanges.length === 0 && unrelated.newRanges.length === 0, 'skips noisy marks on unrelated lines');
}

// 6. highlightHunkLines highlights old & new streams independently and overlays inline word-diff marks.
{
  const lines = [
    { kind: 'context', content: 'SELECT' },
    { kind: 'del', content: '  fcl.time_created_local :: DATE AS date_nk,' },
    { kind: 'add', content: '  fcl.date_crm_lead_created_nk :: DATE AS date_nk,' },
    { kind: 'context', content: 'FROM dev_modl.fact_crm_leads' },
    { kind: 'meta', content: '\\ No newline at end of file' },
  ];
  const out = highlightHunkLines(lines, 'layers/modl/query.sql');
  ok(out.length === 5, 'returns one HTML line per diff line');
  ok(out[0].includes('hljs-keyword'), 'context SQL keyword highlighted');
  ok(out[1].includes('hljs-keyword') && out[1].includes('diff-word-del'), 'del line has both syntax & word-diff');
  ok(out[2].includes('hljs-keyword') && out[2].includes('diff-word-add'), 'add line has both syntax & word-diff');
  ok(stripTags(out[1]) === lines[1].content, 'del line visible text preserved');
  ok(stripTags(out[2]) === lines[2].content, 'add line visible text preserved');
  ok(out[4] === '\\ No newline at end of file', 'meta line escaped cleanly');
}

const checkSource = (path: string, source: string, ...tokens: string[]): string[] => {
  const rows = highlightCodeLines(source, path);
  ok(rows.map(stripTags).join('\n') === source, `${path} preserves visible source and line breaks`);
  for (const row of rows) {
    ok((row.match(/<span /g)?.length ?? 0) === (row.match(/<\/span>/g)?.length ?? 0), `${path} balanced row`);
  }
  for (const token of tokens) ok(rows.some(row => row.includes(token)), `${path} highlights ${token}`);
  return rows;
};

// Components mix several languages, often in a single line or expression.
{
  const rows = checkSource('Counter.svelte', [
    '<script lang="ts">',
    '  let count: number = $state(1);',
    '</script>',
    '{#if count > 0}',
    '  <button class:active={count > 1} onclick={() => { count += 1 }}>{count}</button>',
    '{:else}',
    "  {@render empty('}')}",
    '{/if}',
    '<style lang="scss">',
    '  .active { color: #123; }',
    '</style>',
  ].join('\n'), 'hljs-template-variable', 'hljs-selector-class', 'hljs-attribute');
  ok(rows[1].includes('hljs-built_in">$state') && rows[1].includes('hljs-keyword">let'), 'Svelte TS and runes');
  ok(rows[3].includes('hljs-keyword">{#if') && rows[7].includes('hljs-keyword">{/if'), 'Svelte control flow');
  ok(rows[4].includes('hljs-attr">class:active') && rows[4].includes('hljs-name">button'), 'Svelte markup');
  checkSource('model.svelte.ts', 'export const value = $derived(a + b);', 'hljs-built_in">$derived');
  checkSource('Page.vue', '<template><p v-if="ok">{{ user.name }}</p></template>\n<script setup lang="ts">const ok = true</script>',
    'hljs-template-variable', 'hljs-attr">v-if', 'hljs-keyword">const');
  checkSource('View.astro', '---\nconst props = Astro.props;\n---\n<h2>{props.name}</h2>', 'hljs-keyword', 'hljs-name', 'hljs-template-variable');
  checkSource('x.component.html', '<div *ngIf="show">{{ title }}</div>', 'hljs-attr', 'hljs-template-variable');
  checkSource('Card.tsx', '<Card style={{ color: "red" }} text={"}"} />', 'hljs-name">Card', 'hljs-string', 'hljs-template-variable');
  checkSource('Home.jsx', 'return <div className="hero">Hello</div>', 'hljs-keyword', 'hljs-name');
  checkSource('welcome.blade.php', '@if($ok)<p>{{ $value }}</p>@endif', 'hljs-keyword', 'hljs-variable');
  checkSource('view.ejs', '<p><%= user.name %></p>', 'hljs-property');
  checkSource('index.razor', '@code { int counter = 0; }', 'hljs-number');
  checkSource('main.tf', 'resource "server" "test" { count = 1 }', 'hljs-keyword', 'hljs-attr');
  checkSource('schema.prisma', 'model User {\n  id Int @id\n}', 'hljs-keyword', 'hljs-type', 'hljs-meta');
  {
    const gd = checkSource('scripts/player.gd', [
      '@tool',
      'class_name Player',
      'extends CharacterBody2D',
      'signal damaged(amount: int)',
      '@export var speed: float = 240.0',
      '@onready var sprite: Sprite2D = $Visuals/Sprite2D',
      'func _physics_process(delta: float) -> void:',
      '  # Apply velocity',
      '  var dir: Vector2 = Vector2.ZERO',
      '  velocity = dir * clampf(speed, 0.0, 500.0)',
      '  var name_id := &"player"',
      '  """multi',
      '  line"""',
    ].join('\n'),
      'hljs-meta">@tool',
      'hljs-title class_">Player',
      'hljs-title class_">CharacterBody2D',
      'hljs-title function_">damaged',
      'hljs-meta">@export',
      'hljs-variable">$Visuals/Sprite2D',
      'hljs-title function_">_physics_process',
      'hljs-comment"># Apply velocity',
      'hljs-type">Vector2',
      'hljs-built_in">clampf',
      'hljs-string">&amp;&quot;player&quot;',
    );
    ok(gd[11].includes('hljs-string') && gd[12].includes('hljs-string'), 'GDScript multiline string spans both rows');
  }
  checkSource('bin/task', '#!/usr/bin/env python3\ndef test(): pass', 'hljs-keyword');
}

// Fragments start mid-block, including renamed files with different old/new syntax.
{
  checkSource('App.svelte', '  let total = $state(2);', 'hljs-keyword', 'hljs-built_in');
  checkSource('App.svelte', '  button { display: flex; }', 'hljs-selector-tag', 'hljs-attribute');
  checkSource('App.svelte', '  class:active={i === 1}', 'hljs-template-variable');
  checkSource('App.vue', '  color: #fff;\n  margin: 2px;', 'hljs-attribute', 'hljs-number');
  checkSource('App.svelte', 'const a = 1;\n</script>\n{#if a}<h1>{a}</h1>{/if}', 'hljs-keyword">const', 'hljs-name', 'hljs-template-variable');
  const lines = [
    { kind: 'del', content: '  let total = $state(1);' },
    { kind: 'add', content: '  let total = $state(2);' },
  ];
  const result = highlightHunkLines(lines, 'App.svelte');
  for (const [i, line] of lines.entries()) {
    ok(stripTags(result[i]) === line.content, 'component word marks preserve code');
    ok(result[i].includes('hljs-built_in') && result[i].includes(`diff-word-${line.kind}`), 'runes and word marks');
  }
  const renamed = highlightHunkLines([
    { kind: 'del', content: 'def test(): pass' },
    { kind: 'add', content: '<Widget />' },
  ], 'Widget.svelte', 'old.py');
  ok(renamed[0].includes('hljs-keyword">def') && renamed[1].includes('hljs-name">Widget'), 'renamed file uses both paths');
  const html = checkSource('App.svelte', '<img src="x" onerror={danger()} />\n{"<&>"}');
  ok(!html.join('').includes('<img'), 'component markup is escaped');
  const oversized = checkSource('Big.svelte', '<script>' + 'x'.repeat(200_000));
  ok(oversized[0].startsWith('&lt;script&gt;'), 'oversized input uses escaped fallback');
}

console.log('codeHighlight tests passed');
