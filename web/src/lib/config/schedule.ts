import type { Maintenance } from '#lib/api/index.ts';
import { clockTime, dayName, duration, plural, shortDate } from '#lib/format.ts';
import { reachOfAll, type Linked } from './graph.ts';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** Midnight at the start of a day in this browser's time zone, some days away. Survives clock changes. */
export function dayStart(at: string | number | Date, days = 0): Date {
	const date = new Date(at);
	return new Date(date.getFullYear(), date.getMonth(), date.getDate() + days);
}

/** "2026-12-20" in this browser's time zone, to tell days apart. */
export function dayKey(at: string | number | Date): string {
	const date = new Date(at);
	return [date.getFullYear(), date.getMonth() + 1, date.getDate()].map((n) => String(n).padStart(2, '0')).join('-');
}

/** "22:00 to 23:30", and the day it ends when that's another one: "22:00 to 02:00 on 28 Dec". */
export function timeRange(window: Pick<Maintenance, 'startsAt' | 'endsAt'>): string {
	const { startsAt, endsAt } = window;
	const otherDay = dayKey(startsAt) !== dayKey(endsAt);
	return `${clockTime(startsAt)} to ${clockTime(endsAt)}${otherDay ? ` on ${shortDate(endsAt)}` : ''}`;
}

/** Whether it's over, going on or still to come, for the order of the page. */
export interface Agenda {
	active: Maintenance[];
	/** By the day they start, soonest first. */
	days: { key: string; date: Date; windows: Maintenance[] }[];
	/** Done or called off, by month, latest first. */
	months: { key: string; date: Date; windows: Maintenance[] }[];
}

export function agenda(windows: readonly Maintenance[]): Agenda {
	const soonest = windows.toSorted((a, b) => Date.parse(a.startsAt) - Date.parse(b.startsAt));
	const group = (list: Maintenance[], keyOf: (m: Maintenance) => string, dateOf: (m: Maintenance) => Date) =>
		[...Map.groupBy(list, keyOf)].map(([key, found]) => ({ key, date: dateOf(found[0]!), windows: found }));
	return {
		active: soonest.filter((m) => m.status === 'active'),
		days: group(
			soonest.filter((m) => m.status === 'scheduled'),
			(m) => dayKey(m.startsAt),
			(m) => dayStart(m.startsAt)
		),
		months: group(
			soonest.filter((m) => m.status === 'completed' || m.status === 'cancelled').toReversed(),
			(m) => dayKey(m.startsAt).slice(0, 7),
			(m) => dayStart(m.startsAt)
		)
	};
}

export interface CalendarDay {
	key: string;
	date: Date;
	when: 'past' | 'today' | 'future';
	/** What touches this day, cancelled work left out. */
	windows: Maintenance[];
}

/** Whole weeks from the one that `now` is in. `firstDay` is 1 for Monday to 7 for Sunday. */
export function calendar(windows: readonly Maintenance[], now: number, weeks: number, firstDay = 1): CalendarDay[][] {
	const today = dayStart(now);
	const back = (today.getDay() + 7 - (firstDay % 7)) % 7;
	const planned = windows
		.filter((m) => m.status !== 'cancelled')
		.toSorted((a, b) => Date.parse(a.startsAt) - Date.parse(b.startsAt));
	return Array.from({ length: weeks }, (_, week) =>
		Array.from({ length: 7 }, (_, weekday) => {
			const date = dayStart(today, week * 7 + weekday - back);
			const next = dayStart(date, 1).getTime();
			return {
				key: dayKey(date),
				date,
				when: date.getTime() === today.getTime() ? ('today' as const) : date < today ? ('past' as const) : ('future' as const),
				windows: planned.filter((m) => Date.parse(m.startsAt) < next && Date.parse(m.endsAt) > date.getTime())
			};
		})
	);
}

/** The first day of the week where this person lives: 1 for Monday to 7 for Sunday. */
export function firstWeekday(language: string): number {
	try {
		const locale = new Intl.Locale(language) as Intl.Locale & {
			getWeekInfo?: () => { firstDay: number };
			weekInfo?: { firstDay: number };
		};
		return (locale.getWeekInfo?.() ?? locale.weekInfo)?.firstDay ?? 1;
	} catch {
		return 1;
	}
}

/** A sensible start for work planned on a day: the evening, or the next half hour when that has passed. */
export function usualStart(day: Date, now: number): Date {
	const evening = new Date(day.getFullYear(), day.getMonth(), day.getDate(), 21);
	if (evening.getTime() > now) return evening;
	return new Date(Math.ceil((now + 1) / (30 * MINUTE)) * 30 * MINUTE);
}

/**
 * Components that go into maintenance along with the chosen ones, because they need them. The server
 * works this out by itself; people planning the work should know before.
 */
export function alongside<T extends Linked>(components: readonly T[], chosen: readonly string[]): T[] {
	return chosen.length ? reachOfAll(components, chosen, 'breaks') : [];
}

/** Other planned or running work at the same time that shares a component. */
export function clashes(
	draft: { id?: string | undefined; startsAt: string | undefined; endsAt: string | undefined; componentIds: readonly string[] },
	windows: readonly Maintenance[]
): Maintenance[] {
	const { startsAt, endsAt } = draft;
	if (!startsAt || !endsAt) return [];
	return windows.filter(
		(m) =>
			m.id !== draft.id &&
			(m.status === 'scheduled' || m.status === 'active') &&
			Date.parse(m.startsAt) < Date.parse(endsAt) &&
			Date.parse(m.endsAt) > Date.parse(startsAt) &&
			m.componentIds.some((id) => draft.componentIds.includes(id))
	);
}

/** Where a window stands, in a few words: "Starts in 22 h", "20 min left", "Took 1h 05m". */
export function standing(
	window: Pick<Maintenance, 'status' | 'startsAt' | 'endsAt' | 'startedAt' | 'completedAt'>,
	now: number
): string {
	const { status, startsAt, endsAt, startedAt, completedAt } = window;
	if (status === 'scheduled') {
		const left = Date.parse(startsAt) - now;
		// Half a day ahead, nobody plans by the minute.
		const rounded = left > 12 * HOUR ? Math.round(left / HOUR) * HOUR : left;
		return left > 0 ? `Starts in ${roughly(rounded)}` : 'Starts any moment';
	}
	if (status === 'active') {
		const left = Date.parse(endsAt) - now;
		return left > 0 ? `${roughly(left)} left` : 'Ends any moment';
	}
	if (status === 'cancelled') return "Didn't happen";
	return startedAt && completedAt ? `Took ${duration(Date.parse(completedAt) - Date.parse(startedAt))}` : 'Finished';
}

/** One rounded unit is enough for planning, two when it's only hours: "3 h 20 min", "2 days". */
export function roughly(ms: number): string {
	const minutes = Math.max(1, Math.round(ms / MINUTE));
	if (minutes < 60) return `${minutes} min`;
	if (minutes < 24 * 60) return minutes % 60 ? `${Math.floor(minutes / 60)} h ${minutes % 60} min` : `${minutes / 60} h`;
	return plural(Math.round(minutes / (24 * 60)), 'day');
}

/** How much of a running window has passed, from 0 to 1. */
export function progress(window: Pick<Maintenance, 'startsAt' | 'endsAt' | 'startedAt'>, now: number): number {
	const from = Date.parse(window.startedAt ?? window.startsAt);
	const whole = Date.parse(window.endsAt) - from;
	return whole > 0 ? Math.min(1, Math.max(0, (now - from) / whole)) : 1;
}

/** A time that may be on another day, in a sentence: "at 23:00", "tomorrow at 02:00", "on Wednesday 30 December at 23:00". */
export function atTime(at: string | number | Date, now = Date.now()): string {
	const day = dayName(at, now);
	const clock = `at ${clockTime(new Date(at))}`;
	if (day === 'Today') return clock;
	return /^(Tomorrow|Yesterday)$/.test(day) ? `${day.toLowerCase()} ${clock}` : `on ${day} ${clock}`;
}

/**
 * Where work ends that starts now, earlier than planned. Alerts stay quiet until the end, so it keeps its
 * length instead of running on until the planned end, which may be days away.
 */
export function endIfStartedNow(window: Pick<Maintenance, 'startsAt' | 'endsAt'>, now: number): Date {
	return new Date(now + Date.parse(window.endsAt) - Date.parse(window.startsAt));
}
