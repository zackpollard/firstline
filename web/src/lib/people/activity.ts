import type { ToolCall } from '#lib/api/index.ts';
import { dayName } from '#lib/format.ts';

export type Show = 'all' | 'changes' | 'refused' | 'failed';

const acting = new Set<ToolCall['class']>(['operate', 'write', 'dangerous']);
const ahead = new Set<ToolCall['status']>(['pending_approval', 'approved', 'running']);

export function wanted(call: ToolCall, show: Show): boolean {
	if (show === 'changes') return acting.has(call.class);
	if (show === 'refused') return call.ran === 'no' && !ahead.has(call.status);
	if (show === 'failed') return call.status === 'failed' || call.isError;
	return true;
}

/** What to load after the oldest call so far: the API takes unix milliseconds. */
export const olderThan = (calls: readonly ToolCall[]) =>
	calls.length ? Math.min(...calls.map((call) => Date.parse(call.requestedAt))) : undefined;

/** Puts older calls behind the newest page, which is loaded again as things happen. */
export function joined(newest: readonly ToolCall[], older: readonly ToolCall[]): ToolCall[] {
	const known = new Set(newest.map((call) => call.id));
	return [...newest, ...older.filter((call) => !known.has(call.id))];
}

/** Calls by day, newest first, for headings like "Today". */
export function byDay(calls: readonly ToolCall[], now: number): { day: string; calls: ToolCall[] }[] {
	const groups: { day: string; calls: ToolCall[] }[] = [];
	for (const call of calls) {
		const day = dayName(new Date(call.requestedAt), now);
		const last = groups.at(-1);
		if (last?.day === day) last.calls.push(call);
		else groups.push({ day, calls: [call] });
	}
	return groups;
}

/** A call's arguments in one line, for a row: `container photos-db, lines 200`. */
export function argsInShort(args: unknown): string {
	if (typeof args !== 'object' || args === null) return '';
	return Object.entries(args)
		.map(([name, value]) => `${name} ${typeof value === 'string' ? value : JSON.stringify(value)}`)
		.join(', ');
}
