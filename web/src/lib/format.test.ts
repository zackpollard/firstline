import { describe, expect, it } from 'vitest';
import {
	compareTimes,
	dayName,
	duration,
	exactValue,
	fromLocalInput,
	lasting,
	listed,
	plural,
	relativeTime,
	slugify,
	spokenDuration,
	toLocalInput,
	visible,
	webLink
} from './format.ts';

const now = Date.parse('2026-12-20T03:12:00Z');
const at = (seconds: number) => new Date(now + seconds * 1000);

describe('relativeTime', () => {
	it.each([
		[-5, 'just now'],
		[-60, '1 min ago'],
		[-59 * 60, '59 min ago'],
		[-59.8 * 60, '1 h ago'],
		[-23.8 * 3600, '1 day ago'],
		[-2 * 86_400, '2 days ago'],
		[30, 'in under a minute'],
		[41 * 60, 'in 41 min'],
		[86_400, 'in 1 day']
	])('says %i seconds as %s', (seconds, text) => {
		expect(relativeTime(at(seconds), now)).toBe(text);
	});

	it('gives the date after a week', () => {
		expect(relativeTime(at(-10 * 86_400), now)).toMatch(/10/);
		expect(relativeTime(at(-400 * 86_400), now)).toMatch(/2025/);
	});
});

it.each([
	[0, '0s'],
	[45_000, '45s'],
	[724_000, '12m 04s'],
	[3_600_000, '1h'],
	[12_000_000, '3h 20m'],
	[187_200_000, '2d 4h'],
	[-5_000, '0s']
])('shows %i ms as %s', (ms, text) => {
	expect(duration(ms)).toBe(text);
});

it('spells out settings', () => {
	expect([90, 300, 7200, 86_400, 1, 0].map(spokenDuration)).toEqual([
		'90 seconds',
		'5 minutes',
		'2 hours',
		'1 day',
		'1 second',
		'0 seconds'
	]);
});

it('counts and lists', () => {
	expect(plural(1, 'check')).toBe('1 check');
	expect(plural(2, 'check')).toBe('2 checks');
	expect(listed([])).toBe('');
	expect(listed(['Photos', 'Mail'])).toBe('Photos and Mail');
	expect(listed(['a', 'b', 'c'])).toBe('a, b and c');
	expect(listed(['a', 'b', 'c', 'd', 'e'])).toBe('a, b and 3 more');
});

it('makes slugs', () => {
	expect(slugify('  Café & Bar! ')).toBe('cafe-bar');
});

it('takes local date inputs there and back', () => {
	expect(fromLocalInput(toLocalInput('2026-07-01T09:30:00.000Z'))).toBe('2026-07-01T09:30:00.000Z');
	expect(fromLocalInput('')).toBeUndefined();
});

it('tells values apart that look the same', () => {
	expect(exactValue('false')).toBe('"false"');
	expect(exactValue(false)).toBe('false');
	expect(exactValue('a\nb')).toBe('"a\\nb"');
	expect(exactValue({ path: '/srv' })).toBe('{"path":"/srv"}');
});

it('shows characters that could hide or reorder text', () => {
	expect(visible(`a${String.fromCodePoint(0x202e)}b${String.fromCodePoint(0x200b)}c\u0007\r\n\td é 日本`)).toBe(
		'a\\u{202e}b\\u{200b}c\\u{7}\\u{d}\n\td é 日本'
	);
});

it('sorts API times, whose fractions have no zeros at the end', () => {
	expect(['2026-12-20T03:00:00.5Z', '2026-12-20T03:00:00Z', '2026-12-20T03:00:00.12Z'].toSorted(compareTimes)).toEqual([
		'2026-12-20T03:00:00Z',
		'2026-12-20T03:00:00.12Z',
		'2026-12-20T03:00:00.5Z'
	]);
});

it('only makes links of web addresses', () => {
	expect(webLink(' https://kuma.example/dashboard/1 ')).toBe('https://kuma.example/dashboard/1');
	for (const address of ['javascript:alert(1)', 'data:text/html,x', '//evil.example', '/app/', ''])
		expect(webLink(address)).toBeUndefined();
});

it('names days, with the year only when it is another one', () => {
	const local = (date: number, hour = 12) => new Date(2026, 11, date, hour);
	const noon = local(20).getTime();
	expect([local(20, 1), local(21, 23), local(19, 0)].map((date) => dayName(date, noon))).toEqual([
		'Today',
		'Tomorrow',
		'Yesterday'
	]);
	expect(dayName(local(27), noon)).toContain('27');
	expect(dayName(local(27), noon)).not.toContain('2026');
	expect(dayName(new Date(2027, 0, 3), noon)).toContain('2027');
});

it('says how long something has lasted', () => {
	const after = (minutes: number) => lasting(at(-minutes * 60), now);
	expect([-1, 0.5, 13, 59, 60, 60 * 23, 60 * 24].map(after)).toEqual([
		'just now',
		'just now',
		'for 13 min',
		'for 59 min',
		'for 1 h',
		'for 23 h',
		'for 1 day'
	]);
	expect(after(60 * 24 * 11)).toMatch(/^since .*9/);
});
