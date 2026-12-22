import { searchProjects } from './projectSearch.ts';
import type { Project } from '../bindings/steel/internal/store/models.js';

const eq = (actual: unknown, expected: unknown, label: string): void => {
  const a = JSON.stringify(actual);
  const e = JSON.stringify(expected);
  if (a !== e) throw new Error(`${label}: expected ${e}, got ${a}`);
};

const mk = (id: string, name: string, folder = `C:\\work\\${id}`): Project => ({
  id,
  name,
  folder,
  description: '',
  documentation: '',
  context: '',
  createdAt: '',
  updatedAt: '',
});

const list = [
  mk('1', 'Steel'),
  mk('2', 'drizzle data project'),
  mk('3', 'billing service'),
  mk('4', 'design system'),
  mk('5', 'drizzle mobile'),
];

// Empty query returns 4 most recent.
eq(searchProjects(list, '').map((p) => p.id), ['1', '2', '3', '4'], 'empty query');

// Mid-word substring ("izz") matches drizzle projects.
eq(searchProjects(list, 'izz').map((p) => p.id), ['5', '2'], 'mid-word substring');

// Fragmented multi-token ("izz data") ranks "drizzle data project" #1.
eq(searchProjects(list, 'izz data').map((p) => p.id), ['2'], 'multi-token');

// Scattered subsequence ("drzdp") still matches "drizzle data project".
eq(searchProjects(list, 'drzdp').map((p) => p.id), ['2'], 'subsequence');

// Prefix match beats distant subsequence.
eq(searchProjects(list, 'ste')[0]?.id, '1', 'prefix priority');

// Non-matching query returns empty list.
eq(searchProjects(list, 'zzzzz'), [], 'no match');

console.log('projectSearch tests passed');
