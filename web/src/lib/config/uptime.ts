import type { DayUptime, Uptime } from '#lib/api/index.ts';
import { duration } from '#lib/format.ts';

/** "99.98%". Rounded down, so it only says 100% when nothing was down at all. */
export function percentText(percent: number | null): string {
	if (percent === null) return 'No data yet';
	if (percent >= 100) return '100%';
	const digits = percent < 99 ? 1 : percent < 99.99 ? 2 : 3;
	const scale = 10 ** digits;
	return `${(Math.floor(percent * scale) / scale).toFixed(digits)}%`;
}

/** The date of a day bar. Days are whole days in the status page's time zone, so they have no time here. */
export function barDate(day: Pick<DayUptime, 'date'>): string {
	const [year, month, date] = day.date.split('-').map(Number) as [number, number, number];
	return new Date(year, month - 1, date).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' });
}

/** What happened on one day: "Down for 14m, degraded for 3m". */
export function dayText(day: DayUptime): string {
	if (!day.hasData) return 'No data';
	const said = [
		day.outageSeconds && `down for ${duration(day.outageSeconds * 1000)}`,
		day.degradedSeconds && `degraded for ${duration(day.degradedSeconds * 1000)}`
	].filter(Boolean);
	if (!said.length) return day.worst === 'maintenance' ? 'In maintenance for a while' : 'Nothing wrong';
	const text = said.join(', ');
	return text.charAt(0).toUpperCase() + text.slice(1);
}

/** The day to start at: the latest one with trouble, or the last. */
export function notableDay(days: readonly DayUptime[]): number {
	const found = days.findLastIndex((day) => day.worst === 'outage' || day.worst === 'degraded');
	return found === -1 ? days.length - 1 : found;
}

/** In words, for people who can't see the bars. */
export function uptimeSummary(uptime: Uptime): string {
	const bad = uptime.days.filter((day) => day.worst === 'outage' || day.worst === 'degraded').length;
	const trouble = bad === 0 ? 'no days with trouble' : bad === 1 ? '1 day with trouble' : `${bad} days with trouble`;
	return uptime.percent === null
		? 'No uptime data yet'
		: `${percentText(uptime.percent)} uptime, ${trouble} in ${uptime.days.length}`;
}
