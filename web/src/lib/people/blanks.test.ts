import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vitest';
import { blanks, pieces, templates } from './blanks.ts';

const shared = JSON.parse(readFileSync('../internal/policy/testdata/blanks.json', 'utf8')) as {
	blanks: { name: string; pattern: string }[];
	patterns: { pattern: string; values: string[] | null }[];
};

describe('blanks', () => {
	it('are the ones the server has', () => {
		expect(shared.blanks.length).toBeGreaterThan(0);
		expect(blanks).toEqual(shared.blanks);
	});

	it.each(shared.patterns)('reads $pattern as the server does', ({ pattern, values }) => {
		expect(templates(pattern) ?? null).toEqual(values);
	});

	it('leaves a pattern alone that only looks like one of them', () => {
		// Without the backslash the dot is any character, which the plain text wouldn't say.
		expect(templates('app.lock')).toBeUndefined();
		expect(templates('[A-Za-z0-9_][A-Za-z0-9_.:@+-]*|x')).toBeUndefined();
		// Text that has the name of a blank in it would read like the blank.
		expect(templates('echo \\{name\\}')).toBeUndefined();
	});

	it('come apart from the text around them', () => {
		expect(pieces('tail -n {number} /var/log{path}')).toEqual([
			{ text: 'tail -n ', blank: false },
			{ text: '{number}', blank: true },
			{ text: ' /var/log', blank: false },
			{ text: '{path}', blank: true }
		]);
		expect(pieces('{other} {name}')).toEqual([
			{ text: '{other} ', blank: false },
			{ text: '{name}', blank: true }
		]);
	});
});
