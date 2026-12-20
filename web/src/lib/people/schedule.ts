import type { Rota, RotaOverride } from '#lib/api/index.ts';
import { compareTimes } from '../format.ts';
import { DAY, instantOf, startOfWeek, wallOf } from './zoned.ts';

type RotaShape = Pick<Rota, 'id' | 'timezone' | 'startsAt' | 'shiftDays' | 'members'>;

/** A stretch with one person on call. */
export interface Turn {
	from: number;
	to: number;
	/** Null before the rota's first shift, or when nobody is on it. */
	userId: string | null;
	/** The cover that puts them there, if it isn't their own turn. */
	cover: RotaOverride | undefined;
	/** Whose turn it would be without cover. */
	insteadOf: string | null;
}

/** When shift number `n` starts. Shifts change at the same local time, also across a clock change. */
export function shiftStart(rota: RotaShape, n: number): number {
	const first = Date.parse(rota.startsAt);
	return n === 0 ? first : instantOf(wallOf(first, rota.timezone) + n * rota.shiftDays * DAY, rota.timezone);
}

function shiftNumber(rota: RotaShape, at: number): number {
	const days = (wallOf(at, rota.timezone) - wallOf(Date.parse(rota.startsAt), rota.timezone)) / DAY;
	let n = Math.floor(days / rota.shiftDays);
	// Around a clock change the estimate can be one off in either direction.
	while (shiftStart(rota, n + 1) <= at) n++;
	while (shiftStart(rota, n) > at) n--;
	return n;
}

/** The cover in force at a moment. Where covers overlap, the one that started last wins. */
function coverAt(rota: RotaShape, overrides: readonly RotaOverride[], at: number): RotaOverride | undefined {
	return overrides
		.filter((o) => o.rotaId === rota.id && Date.parse(o.startsAt) <= at && at < Date.parse(o.endsAt))
		.sort((a, b) => compareTimes(b.startsAt, a.startsAt))[0];
}

/** Who is on call between two moments, turn by turn. */
export function turns(rota: RotaShape, overrides: readonly RotaOverride[], from: number, to: number): Turn[] {
	const usable = rota.members.length > 0 && rota.shiftDays >= 1 && !Number.isNaN(Date.parse(rota.startsAt));
	const edges = new Set([from, to]);
	const add = (at: number) => {
		if (at > from && at < to) edges.add(at);
	};
	if (usable) {
		add(Date.parse(rota.startsAt));
		for (let n = Math.max(0, shiftNumber(rota, from)); ; n++) {
			const start = shiftStart(rota, n);
			if (start >= to) break;
			add(start);
		}
	}
	for (const o of overrides) {
		if (o.rotaId !== rota.id) continue;
		add(Date.parse(o.startsAt));
		add(Date.parse(o.endsAt));
	}

	const points = [...edges].sort((a, b) => a - b);
	const found: (Turn & { shift: number })[] = [];
	for (const [i, start] of points.slice(0, -1).entries()) {
		const shift = usable ? shiftNumber(rota, start) : -1;
		const own = shift >= 0 ? rota.members[shift % rota.members.length]! : null;
		const cover = coverAt(rota, overrides, start);
		const last = found.at(-1);
		if (last && last.shift === shift && last.cover?.id === cover?.id) last.to = points[i + 1]!;
		else
			found.push({ from: start, to: points[i + 1]!, userId: cover?.userId ?? own, cover, insteadOf: cover ? own : null, shift });
	}
	return found.map(({ shift: _, ...turn }) => turn);
}

/** Who is on call at a moment, with the whole of their turn, as far ahead as `days`. */
export function turnAt(rota: RotaShape, overrides: readonly RotaOverride[], at: number, days = 100): Turn | undefined {
	return turns(rota, overrides, at, at + days * DAY)[0];
}

export interface Week {
	/** Midnight on Monday, as a wall time in the rota's zone. */
	wall: number;
	parts: (Turn & {
		/** Where it starts and how wide it is, as parts of the week. */
		left: number;
		width: number;
		/** Whether the turn started before this week, or goes on after it. */
		before: boolean;
		after: boolean;
		/** Whether it can be pressed for the turn: all but the narrow ends of turns whose larger part is in another week. */
		handle: boolean;
	})[];
}

/** Narrower than about a day there's nothing to hit on a phone. */
const NARROW = 0.15;

/** The schedule week by week, from the Monday of this week, in the rota's own time zone. */
export function weeks(rota: RotaShape, overrides: readonly RotaOverride[], now: number, count: number): Week[] {
	const zone = rota.timezone;
	const monday = startOfWeek(wallOf(now, zone));
	const from = instantOf(monday, zone);
	const all = turns(rota, overrides, from, instantOf(monday + count * 7 * DAY, zone));
	const shown = Array.from({ length: count }, (_, i) => {
		const wall = monday + i * 7 * DAY;
		const parts = all.flatMap((turn) => {
			const left = Math.max(0, (wallOf(turn.from, zone) - wall) / (7 * DAY));
			const right = Math.min(1, (wallOf(turn.to, zone) - wall) / (7 * DAY));
			if (right <= left) return [];
			const before = wallOf(turn.from, zone) < wall;
			return [{ ...turn, left, width: right - left, before, after: wallOf(turn.to, zone) > wall + 7 * DAY }];
		});
		return { wall, parts };
	});
	const widest = new Map<number, number>();
	for (const { parts } of shown)
		for (const part of parts) widest.set(part.from, Math.max(part.width, widest.get(part.from) ?? 0));
	return shown.map(({ wall, parts }) => ({
		wall,
		parts: parts.map((part) => ({ ...part, handle: part.width >= NARROW || part.width === widest.get(part.from) }))
	}));
}

/**
 * Someone's next turn after now, or the one they're in. It looks through all cover that's planned and one
 * whole round of the rota after it, because only then does everybody on it surely get their turn.
 */
export function nextTurn(rota: RotaShape, overrides: readonly RotaOverride[], userId: string, now: number): Turn | undefined {
	const round = Math.max(1, rota.members.length) * Math.max(1, rota.shiftDays) * DAY;
	const start = Math.max(now, Date.parse(rota.startsAt) || now);
	const covers = overrides.filter((o) => o.rotaId === rota.id).map((o) => Date.parse(o.endsAt));
	return turns(rota, overrides, now, Math.max(start, ...covers) + round + DAY).find((turn) => turn.userId === userId);
}

/** "every week", "every 2 weeks", "every 3 days". */
export function shiftLength(days: number): string {
	if (days === 1) return 'every day';
	if (days === 7) return 'every week';
	return days % 7 === 0 ? `every ${days / 7} weeks` : `every ${days} days`;
}
