import { describe, expect, it } from 'vitest';
import type { ToolCall } from '#lib/api/index.ts';
import { argsInShort, byDay, joined, olderThan, wanted } from './activity.ts';

const call = (id: string, requestedAt: string, extra: Partial<ToolCall> = {}) =>
	({ id, requestedAt, class: 'read', status: 'succeeded', ran: 'yes', isError: false, ...extra }) as ToolCall;

describe('recent actions', () => {
	const a = call('a', '2026-12-20T10:00:00Z');
	const b = call('b', '2026-12-19T23:00:00Z', { class: 'operate', status: 'rejected', ran: 'no' });
	const c = call('c', '2026-12-16T10:00:00Z', { status: 'failed', isError: true });

	it('join up without repeating any, and say where to go on', () => {
		expect(joined([a, b], [b, c]).map((each) => each.id)).toEqual(['a', 'b', 'c']);
		expect(olderThan([a, b, c])).toBe(Date.parse('2026-12-16T10:00:00Z'));
		expect(olderThan([])).toBeUndefined();
	});

	it('are filtered by what came of them', () => {
		expect([a, b, c].filter((each) => wanted(each, 'changes'))).toEqual([b]);
		expect([a, b, c].filter((each) => wanted(each, 'refused'))).toEqual([b]);
		expect([a, b, c].filter((each) => wanted(each, 'failed'))).toEqual([c]);
		const unsent = { ...c, ran: 'no' as const };
		const asked = { ...b, status: 'pending_approval' as const };
		expect([unsent, asked].filter((each) => wanted(each, 'refused'))).toEqual([unsent]);
		expect([a, b, c].filter((each) => wanted(each, 'all'))).toHaveLength(3);
	});

	it('are grouped by day', () => {
		const noon = (day: number) => new Date(2026, 11, day, 12).toISOString();
		const calls = [call('1', noon(20)), call('2', noon(20)), call('3', noon(19)), call('4', noon(16))];
		const days = byDay(calls, new Date(2026, 11, 20, 15).getTime());
		expect(days.map((d) => d.calls.length)).toEqual([2, 1, 1]);
		expect(days.slice(0, 2).map((d) => d.day)).toEqual(['Today', 'Yesterday']);
	});

	it('show their arguments in one line', () => {
		expect(argsInShort({ container: 'db', lines: 20 })).toBe('container db, lines 20');
		expect(argsInShort(null)).toBe('');
	});
});
