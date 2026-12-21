import hljs, { type Mode } from 'highlight.js';

// Git-only grammars: leave existing aliases (especially ts/tsx) and auto-detection alone.
hljs.registerLanguage('svelte-script', () => {
  const ts = hljs.getLanguage('typescript')!.rawDefinition!();
  ts.contains.unshift({
    scope: 'built_in',
    match: /\$(?:state|derived|effect|props|bindable|inspect|host)\b/,
  });
  return { ...ts, aliases: [], disableAutodetect: true };
});

const embedded = (begin: RegExp, end: RegExp, subLanguage: string): Mode => ({
  begin, end, subLanguage, excludeBegin: true, excludeEnd: true,
});

// Let the embedded language consume nested object literals and quoted braces
// instead of treating their first `}` as the end of a template expression.
const expression = (begin: RegExp, end: RegExp, subLanguage: string): Mode => {
  const quoted = [/'(?:\\.|[^'\\])*'/, /"(?:\\.|[^"\\])*"/, /`(?:\\.|[^`\\])*`/]
    .map((match) => ({ match, skip: true }));
  return {
    scope: 'template-variable', begin, end, subLanguage,
    beginScope: 'keyword', endScope: 'punctuation',
    contains: [...quoted, { begin: /\{/, end: /\}/, skip: true, contains: [...quoted, 'self'] }],
  };
};

for (const name of ['svelte', 'vue', 'astro', 'git-jsx']) {
  hljs.registerLanguage(name, () => {
    const script = name === 'svelte' ? 'svelte-script' : 'typescript';
    const contains: Mode[] = [
      hljs.COMMENT(/<!--/, /-->/),
      embedded(/<script\b[^>]*>/i, /<\/script\s*>/i, script),
      embedded(/<style\b[^>]*\blang\s*=\s*['"]?less\b[^>]*>/i, /<\/style\s*>/i, 'less'),
      embedded(/<style\b[^>]*>/i, /<\/style\s*>/i, 'scss'),
      name === 'vue'
        ? expression(/\{\{/, /\}\}/, script)
        : expression(/\{(?:[#:@/]\w+)?/, /\}/, script),
    ];
    if (name === 'astro') contains.unshift(embedded(/^---[ \t]*$/, /^---[ \t]*$/, script));
    return { disableAutodetect: true, subLanguage: 'xml', contains };
  });
}

hljs.registerLanguage('ejs', () => ({
  disableAutodetect: true, subLanguage: 'xml',
  contains: [hljs.COMMENT(/<%#/, /%>/), embedded(/<%[=_-]?/, /[-_]?%>/, 'javascript')],
}));
hljs.registerLanguage('blade', () => ({
  disableAutodetect: true, subLanguage: 'xml',
  contains: [
    hljs.COMMENT(/\{\{--/, /--\}\}/), expression(/\{\{/, /\}\}/, 'php'),
    expression(/\{!!/, /!!\}/, 'php'), { scope: 'keyword', match: /@\w+/ },
    embedded(/<\?php/, /\?>/, 'php'),
  ],
}));
hljs.registerLanguage('razor', () => ({
  disableAutodetect: true, subLanguage: 'xml',
  contains: [hljs.COMMENT(/@\*/, /\*@/), expression(/@(?:code\s*)?\{/, /\}/, 'csharp'),
    { scope: 'template-variable', match: /@[\w.]+/ }],
}));

// Small token sets for common schema/infra files without bundled grammars.
for (const name of ['hcl', 'prisma']) {
  hljs.registerLanguage(name, () => ({
    disableAutodetect: true,
    keywords: {
      keyword: name === 'hcl'
        ? 'terraform provider resource data module variable output locals dynamic for in if'
        : 'model enum type generator datasource view',
      type: name === 'hcl' ? 'string number bool list map set object tuple' : 'String Boolean Int BigInt Float Decimal DateTime Json Bytes',
      literal: 'true false null',
    },
    contains: [
      hljs.C_LINE_COMMENT_MODE, hljs.C_BLOCK_COMMENT_MODE, hljs.HASH_COMMENT_MODE,
      hljs.QUOTE_STRING_MODE, hljs.NUMBER_MODE, { scope: 'meta', match: /@@?[\w.]+/ },
      { scope: 'attr', match: /\b[\w-]+(?=\s*=)/ },
    ],
  }));
}

// Godot GDScript (Godot 3 & 4) grammar for Git diffs.
hljs.registerLanguage('gdscript', () => ({
  disableAutodetect: true,
  keywords: {
    keyword:
      'and as assert await break breakpoint class class_name const continue elif else enum extends ' +
      'for func if in is match not or pass preload return self signal static super trait var void while yield ' +
      'export onready tool setget master puppet remote remotesync mastersync puppetsync sync',
    literal: 'true false null PI TAU INF NAN',
    type:
      'bool int float String StringName NodePath Vector2 Vector2i Vector3 Vector3i Vector4 Vector4i ' +
      'Rect2 Rect2i Transform2D Transform3D Basis Quaternion Plane AABB Projection Color RID Object ' +
      'Callable Signal Array Dictionary Variant PackedByteArray PackedInt32Array PackedInt64Array ' +
      'PackedFloat32Array PackedFloat64Array PackedStringArray PackedVector2Array PackedVector3Array PackedColorArray ' +
      'Node Node2D Node3D Control CanvasItem Resource RefCounted PackedScene SceneTree Tween Timer ' +
      'Camera2D Camera3D CharacterBody2D CharacterBody3D RigidBody2D RigidBody3D Area2D Area3D ' +
      'StaticBody2D StaticBody3D Sprite2D Sprite3D MeshInstance3D AnimationPlayer AudioStreamPlayer ' +
      'Label Button Texture2D ShaderMaterial',
    built_in:
      'abs absf absi acos acosh asin asinh atan atan2 atanh bezier_derivative bezier_interpolate ' +
      'bytes_to_var bytes_to_var_with_objects ceil ceilf ceili clamp clampf clampi cos cosh ' +
      'cubic_interpolate cubic_interpolate_angle cubic_interpolate_angle_in_time cubic_interpolate_in_time ' +
      'db_to_linear deg_to_rad ease error_string exp floor floorf floori fmod fposmod hash ' +
      'instance_from_id inverse_lerp is_equal_approx is_finite is_inf is_instance_id_valid ' +
      'is_instance_valid is_nan is_same is_zero_approx len lerp lerp_angle lerpf linear_to_db ' +
      'load log max maxf maxi min minf mini move_toward nearest_po2 pingpong posmod pow print ' +
      'print_debug print_rich print_verbose printerr printraw prints printt push_error push_warning ' +
      'rad_to_deg rand_from_seed randf randf_range randfn randi randi_range randomize range remap ' +
      'rid_allocate_id rid_from_int64 round roundf roundi seed sign signf signi sin sinh smoothstep ' +
      'snapped snappedf snappedi sqrt step_decimals str str_to_var tan tanh type_convert type_exists ' +
      'type_string typeof var_to_bytes var_to_bytes_with_objects var_to_str weakref wrap wrapf wrapi',
  },
  contains: [
    hljs.HASH_COMMENT_MODE,
    { scope: 'meta', match: /@[A-Za-z_]\w*/ },
    { scope: 'string', begin: /"""/, end: /"""/, contains: [hljs.BACKSLASH_ESCAPE] },
    { scope: 'string', begin: /'''/, end: /'''/, contains: [hljs.BACKSLASH_ESCAPE] },
    { scope: 'string', begin: /[rR&^]?"/, end: /"/, contains: [hljs.BACKSLASH_ESCAPE] },
    { scope: 'string', begin: /[rR&^]?'/, end: /'/, contains: [hljs.BACKSLASH_ESCAPE] },
    {
      scope: 'variable',
      match: /[$%](?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[A-Za-z0-9_/.]+)/,
    },
    {
      scope: 'number',
      match: /\b(?:0[xX][0-9a-fA-F_]+|0[bB][01_]+|\d[\d_]*(?:\.[\d_]+)?(?:[eE][+-]?\d[\d_]*)?)\b|\.\d[\d_]*(?:[eE][+-]?\d[\d_]*)?\b/,
    },
    {
      match: [/\b(?:func|signal)\b/, /\s+/, /[A-Za-z_]\w*/],
      scope: { 1: 'keyword', 3: 'title.function' } as Record<number, string>,
    },
    {
      match: [/\b(?:class_name|class|extends)\b/, /\s+/, /[A-Za-z_]\w*/],
      scope: { 1: 'keyword', 3: 'title.class' } as Record<number, string>,
    },
    {
      match: [/(?:->)\s*/, /[A-Z][A-Za-z0-9_]*/],
      scope: { 2: 'type' } as Record<number, string>,
    },
  ],
}));

const render = (code: string, language: string): string =>
  hljs.highlight(code, { language, ignoreIllegals: true }).value;

// Unified diffs often start inside a component block. Use explicit boundaries
// first, then local syntax, without needing a checkout or a full-file request.
export const highlightSource = (code: string, language: string, path: string): string => {
  if (/\.[jt]sx$/i.test(path) && /^\s*<(?:\/?[a-z]|>)/i.test(code)) return render(code, 'git-jsx');
  if (language === 'xml' && /\.html?$/i.test(path) && code.includes('{{')) return render(code, 'vue');
  if (language !== 'svelte' && language !== 'vue' && language !== 'astro') return render(code, language);

  const script = language === 'svelte' ? 'svelte-script' : 'typescript';
  const boundary = /<(\/?)(script|style)\b/i.exec(code);
  if (boundary?.[1]) {
    const first = boundary[2].toLowerCase() === 'style' ? 'scss' : script;
    return render(code.slice(0, boundary.index), first) + render(code.slice(boundary.index), language);
  }
  if (boundary || /^\s*(?:<|---|\{[#:@/]|\{\{)/.test(code)) return render(code, language);
  if (/^[ \t]*[@:\w-]+=\{/m.test(code)) return render(code, language);
  if (/^[ \t]*(?:import|export|const|let|var|function|interface|type|return|async|if|await|class)\b(?![:=])/m.test(code)) {
    return render(code, script);
  }
  const selector = /^[ \t]*(?:[.#&:][^{\n]*|[a-z][\w-]*(?:[:.#][^{\n]*)?[ \t]*)\{/m;
  const declaration = /^[ \t]*(?:[-a-z][\w-]*[ \t]*:[^;\n]+;|@(?:media|supports|keyframes)\b)/m;
  if (selector.test(code) || declaration.test(code)) {
    return render(code, 'scss');
  }
  if (/<\/?[a-z]|\{[#:@/{\w$]/i.test(code)) return render(code, language);
  return render(code, script);
};
