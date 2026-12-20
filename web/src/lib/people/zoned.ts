/*
 * Wall-clock arithmetic in a time zone, the way the server does it for hours and rotas.
 * A wall time is kept as the timestamp it would have in UTC, so it can be added to and compared.
 */

export const MINUTE = 60_000;
export const DAY = 86_400_000;

const clocks = new Map<string, Intl.DateTimeFormat>();

function clock(zone: string): Intl.DateTimeFormat {
	let known = clocks.get(zone);
	if (!known) {
		const numeric = 'numeric' as const;
		known = new Intl.DateTimeFormat('en-GB', {
			...{ timeZone: zone, hourCycle: 'h23' as const, year: numeric, month: numeric, day: numeric },
			...{ hour: numeric, minute: numeric, second: numeric }
		});
		clocks.set(zone, known);
	}
	return known;
}

/** What a clock on the wall in `zone` shows at an instant. */
export function wallOf(at: number, zone: string): number {
	const part: Record<string, number> = {};
	for (const { type, value } of clock(zone).formatToParts(at)) part[type] = Number(value);
	const seconds = Date.UTC(part['year']!, part['month']! - 1, part['day'], part['hour'], part['minute'], part['second']);
	return seconds + (((at % 1000) + 1000) % 1000);
}

/**
 * When a clock in `zone` first shows a wall time. Of an hour that happens twice it's the first one;
 * a time that's skipped in spring becomes the moment the clock jumps.
 */
export function instantOf(wall: number, zone: string): number {
	const offsetAt = (at: number) => wallOf(at, zone) - at;
	const before = offsetAt(wall - DAY);
	const after = offsetAt(wall + DAY);
	const first = wall - before;
	if (offsetAt(first) === before) return first;
	const second = wall - after;
	if (offsetAt(second) === after) return second;
	let [low, high] = [second, first];
	while (high - low > 1) {
		const middle = Math.floor((low + high) / 2);
		if (offsetAt(middle) === after) high = middle;
		else low = middle;
	}
	return high;
}

/** Midnight at the start of the wall time's day. */
export const startOfDay = (wall: number) => Math.floor(wall / DAY) * DAY;
/** 0 is Sunday, as in the API. */
export const weekday = (wall: number) => new Date(wall).getUTCDay();
/** Midnight on the Monday of the wall time's week. */
export const startOfWeek = (wall: number) => startOfDay(wall) - ((weekday(wall) + 6) % 7) * DAY;

const styles = {
	day: { weekday: 'short', day: 'numeric', month: 'short' },
	time: { hour: '2-digit', minute: '2-digit' },
	weekday: { weekday: 'long' }
} satisfies Record<string, Intl.DateTimeFormatOptions>;

/** "Mon 21 Dec" in a zone. */
export function dayIn(at: number, zone: string): string {
	return new Date(at).toLocaleDateString(undefined, { ...styles.day, timeZone: zone }).replace(',', '');
}

/** "09:00" in a zone. */
export function timeIn(at: number, zone: string): string {
	return new Date(at).toLocaleTimeString(undefined, { ...styles.time, timeZone: zone });
}

/** "Monday" in a zone. */
export function weekdayIn(at: number, zone: string): string {
	return new Date(at).toLocaleDateString(undefined, { ...styles.weekday, timeZone: zone });
}

/** "21:30" today, "09:00 tomorrow", "09:00 on Monday" within a week, then "09:00 on Mon 4 Jan". */
export function momentIn(at: number, zone: string, now: number): string {
	const days = Math.round((startOfDay(wallOf(at, zone)) - startOfDay(wallOf(now, zone))) / DAY);
	const time = timeIn(at, zone);
	if (days === 0) return time;
	if (days === 1) return `${time} tomorrow`;
	return days > 1 && days < 7 ? `${time} on ${weekdayIn(at, zone)}` : `${time} on ${dayIn(at, zone)}`;
}

/** The value of a `datetime-local` input for an instant, in a zone that may not be the browser's. */
export function toZonedInput(at: string | number, zone: string): string {
	return new Date(wallOf(new Date(at).getTime(), zone)).toISOString().slice(0, 16);
}

/** The API time for a `datetime-local` value in a zone, or undefined while it's empty. */
export function fromZonedInput(value: string, zone: string): string | undefined {
	const wall = Date.parse(`${value}Z`);
	return Number.isNaN(wall) ? undefined : new Date(instantOf(wall, zone)).toISOString();
}

/** "Europe/London" as people read it. */
export const zoneName = (zone: string) => zone.replaceAll('_', ' ');

/** "New York", for places where the zone only helps to place someone. */
export const cityOf = (zone: string) => zoneName(zone.split('/').at(-1)!);

/** Whether two zones show the same time now. Their names differ for half the world without it mattering. */
export const sameClock = (a: string, b: string, now: number) => a === b || wallOf(now, a) === wallOf(now, b);
