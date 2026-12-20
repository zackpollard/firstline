import { describe, expect, it } from 'vitest';
import { patternInWords, patternProblem, suggestions } from './grant.ts';

const matches = (pattern: string, value: string) => new RegExp(`^(?:${pattern})$`, 's').test(value);

describe('suggestions', () => {
	it('starts with exactly the approved value, and ends with anything', () => {
		const made = suggestions('photos-db');
		expect(made.map((s) => s.label)).toEqual(['Exactly photos-db', 'Anything at all']);
		expect(matches(made[0]!.pattern, 'photos-db')).toBe(true);
		expect(matches(made[0]!.pattern, 'photos-db2')).toBe(false);
	});

	it('offers other numbers in the same shape', () => {
		const number = suggestions('60G')[1]!;
		expect(number.label).toBe('Any number, written like 60G');
		expect(matches(number.pattern, '8G')).toBe(true);
		expect(matches(number.pattern, '8T')).toBe(false);
	});

	it('only takes real numbers, and leaves other dots alone', () => {
		const decimal = suggestions('1.5G')[1]!.pattern;
		expect(['2G', '0.25G', '.G', '..G', '1.2.3G', '1.G'].map((value) => matches(decimal, value))).toEqual([
			true,
			true,
			false,
			false,
			false,
			false
		]);
		expect(matches(suggestions('v.7')[1]!.pattern, 'v.1.2')).toBe(false);
	});

	it('offers what is beside a path, and nothing above or below it', () => {
		const beside = suggestions('tank/apps/photos.db')[1]!;
		expect(beside.label).toBe('Anything directly in tank/apps/');
		expect(matches(beside.pattern, 'tank/apps/files')).toBe(true);
		expect(matches(beside.pattern, 'tank/apps/files/old')).toBe(false);
		expect(matches(beside.pattern, 'tank/files')).toBe(false);
		for (const name of ['.hidden', '..odd', 'a..b', '...']) expect(matches(beside.pattern, `tank/apps/${name}`), name).toBe(true);
		for (const way of ['.', '..', '']) expect(matches(beside.pattern, `tank/apps/${way}`), way).toBe(false);
	});

	it('always matches the value it came from', () => {
		for (const value of ['60G', 'a/b', '', '200', '{"a":[1]}', '/srv/(x)', 'http://host/ping', 'v1.2', 'two\nlines'])
			for (const { pattern } of suggestions(value)) expect(patternProblem({ value, pattern }), pattern).toBeUndefined();
	});
});

describe('patternProblem', () => {
	it('refuses what is broken, what the server cannot run, and what misses the approved value', () => {
		expect(patternProblem({ value: '60G', pattern: '[0-9' })).toMatch(/valid/);
		expect(patternProblem({ value: '60G', pattern: '(?=6).*' })).toMatch(/Look-around/);
		expect(patternProblem({ value: '60G', pattern: '[0-9]G' })).toMatch(/60G/);
		expect(patternProblem({ value: '60G', pattern: '6' })).toMatch(/60G/);
		expect(patternProblem({ value: 'a)|(b', pattern: 'a)|(b' })).toBeDefined();
	});
});

it('says what a pattern lets through', () => {
	expect(patternInWords('tank/apps/photos\\.db')).toBe('is exactly tank/apps/photos.db');
	expect(patternInWords('.*')).toBe('can be anything');
	expect(patternInWords('[0-9]+G')).toBe('is any number followed by G');
	expect(patternInWords(suggestions('v1.5')[1]!.pattern)).toBe('is v followed by any number');
	expect(patternInWords(suggestions('tank/apps/photos')[1]!.pattern)).toBe('is anything directly in tank/apps/');
	expect(patternInWords('[0-9]+|rm')).toBe('matches [0-9]+|rm');
	expect(patternInWords('(a|b)')).toBe('matches (a|b)');
	expect(patternInWords('')).toBe('is empty');
});
