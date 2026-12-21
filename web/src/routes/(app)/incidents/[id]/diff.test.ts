import { render, screen, cleanup } from '@testing-library/svelte';
import { afterEach, it, expect } from 'vitest';
import Diff from './Diff.svelte';
import { readDiff } from './diff.ts';

afterEach(cleanup);
const header = 'diff --git a/a.yml b/a.yml\n--- a/a.yml\n+++ b/a.yml\n@@ -9,1 +9,2 @@\n';
it('reveals invisible and bidirectional characters and warns about them', () => {
	const { container } = render(Diff, { patch: header + '-old\n+\tnew\u202e\u200b\u00a0\r\n+end\n' });
	expect(screen.getByText(/Invisible or bidirectional/)).toBeTruthy();
	expect(container.textContent).toContain('\\u{9}new\\u{202e}\\u{200b}\\u{a0}\\u{d}');
	expect(container.textContent).not.toContain('\u202e');
});
it('tells a character from text that looks like its escape', () => {
	const shown = (from: string, to: string) => {
		const { files, hidden } = readDiff(`${header}-${from}\n+${to}\n`)!;
		return { hidden, text: files[0]!.rows.slice(1).map((r) => 'text' in r && r.text) };
	};
	expect(shown('\t', '\\u{9}')).toEqual({ hidden: true, text: ['\\u{9}', '\\u{5c}u{9}'] });
	expect(shown('\\u{9}', '\t')).toEqual({ hidden: true, text: ['\\u{5c}u{9}', '\\u{9}'] });
	expect(shown('\\u{5c}u{9}', '\\\u00a0')).toEqual({ hidden: true, text: ['\\u{5c}u{5c}u{9}', '\\\\u{a0}'] });
	expect(shown('\\u{A0}', '\\d+ \\u0009')).toEqual({ hidden: true, text: ['\\u{5c}u{A0}', '\\d+ \\u0009'] });
});
it('keeps header-like edits, folds only context and resets numbers at each hunk', () => {
	const files = readDiff(
		header +
			'--- old\n+++ new\n' +
			' same\n'.repeat(10) +
			'@@ -42 +45 @@\n-x\n+y\n' +
			header.replaceAll('a.yml', 'b.yml') +
			'+z\n'
	)!.files;
	expect(files.map((f) => f.path)).toEqual(['a.yml', 'b.yml']);
	expect(files[0]!.rows[1]).toMatchObject({ sign: '-', text: '-- old' });
	expect(files[0]!.rows.find(Array.isArray)).toHaveLength(6);
	expect(files[0]!.rows.slice(-3)).toEqual([
		{ sign: '', text: 'From line 45' },
		{ number: 42, sign: '-', text: 'x' },
		{ number: 45, sign: '+', text: 'y' }
	]);
});
