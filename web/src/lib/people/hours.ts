import type { HoursWindow } from '#lib/api/index.ts';
import { DAY, instantOf, MINUTE, startOfDay, wallOf, weekday } from './zoned.ts';

/** Monday first, with the API's numbers, where 0 is Sunday. */
export const week = [
	{ day: 1, short: 'Mon', long: 'Monday' },
	{ day: 2, short: 'Tue', long: 'Tuesday' },
	{ day: 3, short: 'Wed', long: 'Wednesday' },
	{ day: 4, short: 'Thu', long: 'Thursday' },
	{ day: 5, short: 'Fri', long: 'Friday' },
	{ day: 6, short: 'Sat', long: 'Saturday' },
	{ day: 0, short: 'Sun', long: 'Sunday' }
] as const;

/** Minutes since midnight, or undefined for something that isn't a time. */
export function minutesOf(text: string): number | undefined {
	const [, h, m] = /^(\d{2}):(\d{2})$/.exec(text) ?? [];
	if (h === undefined || m === undefined) return undefined;
	const minutes = Number(h) * 60 + Number(m);
	return Number(m) < 60 && minutes <= 1440 ? minutes : undefined;
}

/** Start and length in minutes. An end that isn't after the start is on the next day. */
function stretch(window: HoursWindow): [number, number] | undefined {
	const start = minutesOf(window.start);
	const end = minutesOf(window.end);
	if (start === undefined || end === undefined || start >= 1440) return undefined;
	return [start, end > start ? end : end + 1440];
}

/** What's wrong with hours as they were typed. The server only says that something is. */
export function hoursProblem(windows: readonly HoursWindow[]): string | undefined {
	if (windows.some((w) => !w.days.length)) return 'Choose at least one day for each stretch.';
	const timed = windows.every((w) => minutesOf(w.start) !== undefined && minutesOf(w.end) !== undefined);
	return timed ? undefined : 'Enter when each stretch starts and ends.';
}

export const overnight = (window: HoursWindow) => {
	const start = minutesOf(window.start);
	const end = minutesOf(window.end);
	return start !== undefined && end !== undefined && end <= start && end !== 0;
};

export interface InHours {
	/** In hours at this moment. */
	open: boolean;
	/** When that changes. Null when it never does. */
	changes: number | null;
}

/** Whether someone is in hours, and until when or from when. No windows means always. */
export function hoursAt(windows: readonly HoursWindow[], zone: string, now: number): InHours {
	if (!windows.length) return { open: true, changes: null };
	const today = startOfDay(wallOf(now, zone));
	const spans: [number, number][] = [];
	for (let offset = -1; offset <= 15; offset++) {
		const day = today + offset * DAY;
		for (const window of windows) {
			const minutes = stretch(window);
			if (!minutes || !window.days.includes(weekday(day))) continue;
			const from = instantOf(day + minutes[0] * MINUTE, zone);
			const to = instantOf(day + minutes[1] * MINUTE, zone);
			if (to > from) spans.push([from, to]); // One that falls into the hour skipped in spring doesn't happen.
		}
	}
	spans.sort((a, b) => a[0] - b[0]);
	let until: number | undefined;
	for (const [from, to] of spans) {
		if (until === undefined) {
			if (from > now) return { open: false, changes: from };
			if (to > now) until = to;
		} else if (from <= until) until = Math.max(until, to);
	}
	if (until === undefined) return { open: false, changes: null };
	return { open: true, changes: until > now + 7 * DAY ? null : until };
}

/** The stretches of one day that are in hours, as parts of it, for drawing. 0 is midnight and 1 the next one. */
export function dayBars(windows: readonly HoursWindow[], day: number): { from: number; to: number }[] {
	if (!windows.length) return [{ from: 0, to: 1 }];
	const spans = windows.flatMap((window) => {
		const minutes = stretch(window);
		if (!minutes) return [];
		const [start, end] = minutes;
		const found: [number, number][] = [];
		if (window.days.includes(day)) found.push([start, Math.min(end, 1440)]);
		if (end > 1440 && window.days.includes((day + 6) % 7)) found.push([0, end - 1440]);
		return found;
	});
	spans.sort((a, b) => a[0] - b[0]);
	const merged: [number, number][] = [];
	for (const span of spans) {
		const last = merged.at(-1);
		if (last && span[0] <= last[1]) last[1] = Math.max(last[1], span[1]);
		else merged.push([...span]);
	}
	return merged.map(([from, to]) => ({ from: from / 1440, to: to / 1440 }));
}

/** "Mon to Fri", "Sat and Sun", "Mon, Wed and Fri", "every day". */
export function dayList(days: readonly number[]): string {
	const chosen = week.filter((d) => days.includes(d.day));
	if (chosen.length === 7) return 'every day';
	const runs: (typeof week)[number][][] = [];
	for (const day of chosen) {
		const run = runs.at(-1);
		if (run && week.indexOf(run.at(-1)!) + 1 === week.indexOf(day)) run.push(day);
		else runs.push([day]);
	}
	const names = runs.flatMap((run) => (run.length > 2 ? [`${run[0]!.short} to ${run.at(-1)!.short}`] : run.map((d) => d.short)));
	return names.length > 1 ? `${names.slice(0, -1).join(', ')} and ${names.at(-1)}` : (names[0] ?? 'no days');
}

/** "Mon to Fri 09:00–22:00, Sat and Sun 10:00–23:00", or "Any time" without windows. */
export function hoursInWords(windows: readonly HoursWindow[]): string {
	if (!windows.length) return 'Any time, day or night';
	const said = windows.map((w) => {
		const end = w.end === '24:00' || w.end === '00:00' ? 'midnight' : w.end;
		return `${dayList(w.days)} ${w.start}–${end}${overnight(w) ? ' the next day' : ''}`;
	});
	const text = said.join(', ');
	return text.charAt(0).toUpperCase() + text.slice(1);
}
