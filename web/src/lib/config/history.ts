/** What a monitor's probes found, for its chart, and what its job reported. */
import type { Comparison, MonitorHour, MonitorRun } from '#lib/api/index.ts';
import { clockTime, plural } from '#lib/format.ts';

const HOUR = 3_600_000;

/** The spans that people can choose, each in few enough steps to be read on a phone. */
export const spans = [
	{ value: '1', label: 'Day', spoken: 'the last 24 hours', stepHours: 1 },
	{ value: '7', label: 'Week', spoken: 'the last 7 days', stepHours: 2 },
	{ value: '30', label: 'Month', spoken: 'the last 30 days', stepHours: 6 },
	{ value: '365', label: 'Year', spoken: 'the last year', stepHours: 72 }
] as const;
export type Span = (typeof spans)[number]['value'];

export interface Step {
	from: number;
	to: number;
	runs: number;
	failures: number;
	/** Null when nothing worked, or nothing was checked. */
	low: number | null;
	average: number | null;
	high: number | null;
}

/** The hours joined into the steps of a span, the last of which ends with this hour. */
export function stepsOf(hours: readonly MonitorHour[], span: Span, now: number): Step[] {
	const { stepHours } = spans.find((s) => s.value === span)!;
	const size = stepHours * HOUR;
	const count = Math.floor((Number(span) * 24) / stepHours);
	const end = (Math.floor(now / HOUR) + 1) * HOUR;
	const start = end - count * size;
	const steps = Array.from({ length: count }, (_, i): Step & { total: number } => ({
		...{ from: start + i * size, to: start + (i + 1) * size, runs: 0, failures: 0, total: 0 },
		...{ low: null, average: null, high: null }
	}));
	for (const hour of hours) {
		const step = steps[Math.floor((Date.parse(hour.hour) - start) / size)];
		if (!step) continue;
		step.runs += hour.runs;
		step.failures += hour.failures;
		if (hour.averageMs === null) continue;
		step.total += hour.averageMs * (hour.runs - hour.failures);
		step.low = Math.min(step.low ?? Infinity, hour.lowMs ?? hour.averageMs);
		step.high = Math.max(step.high ?? 0, hour.highMs ?? hour.averageMs);
	}
	return steps.map(({ total, ...step }) => ({
		...step,
		average: step.low === null ? null : total / (step.runs - step.failures)
	}));
}

/** All the steps as one. */
export function together(steps: readonly Step[]): Pick<Step, 'runs' | 'failures' | 'average'> {
	const runs = steps.reduce((sum, s) => sum + s.runs, 0);
	const failures = steps.reduce((sum, s) => sum + s.failures, 0);
	const total = steps.reduce((sum, s) => sum + (s.average ?? 0) * (s.runs - s.failures), 0);
	return { runs, failures, average: runs > failures ? total / (runs - failures) : null };
}

/**
 * Where the chart ends: a round number above the averages and nearly all of the peaks. One answer that took ten
 * seconds would otherwise press everything else flat. Below 2 ms, half of it has no name.
 */
export function topOf(steps: readonly Step[]): number {
	const highs = steps.flatMap((s) => (s.high === null ? [] : [s.high])).toSorted((a, b) => a - b);
	const most = Math.max(...steps.map((s) => s.average ?? 0), highs[Math.floor((highs.length - 1) * 0.95)] ?? 0, 2);
	const unit = 10 ** Math.floor(Math.log10(most));
	return [1, 2, 5, 10].map((n) => n * unit).find((n) => n >= most)!;
}

/** "31 ms", "1.4 s". Times are kept in whole milliseconds, so a machine next door has 0. */
export const milliseconds = (ms: number) =>
	ms < 1 ? 'under 1 ms' : ms < 1000 ? `${Math.round(ms)} ms` : `${(ms / 1000).toFixed(ms < 9950 ? 1 : 0)} s`;

/** "Tue 22 Dec, 14:00 to 16:00", or only the days when a step is that long. */
export function stepDates({ from, to }: Pick<Step, 'from' | 'to'>): string {
	const day = (at: number) => new Date(at).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' });
	if (to - from >= 24 * HOUR) return `${day(from)} to ${day(to - 1)}`;
	return `${day(from)}, ${clockTime(new Date(from))} to ${clockTime(new Date(to))}`;
}

export function stepText(step: Step): string {
	if (!step.runs) return 'Not checked';
	const worked =
		step.average === null
			? ''
			: `${milliseconds(step.average)} on average, from ${milliseconds(step.low!)} to ${milliseconds(step.high!)}`;
	if (!step.failures) return worked;
	const failed =
		step.runs === step.failures
			? `None of ${plural(step.runs, 'check')} worked`
			: `${step.failures} of ${plural(step.runs, 'check')} failed`;
	return worked ? `${worked}. ${failed}` : failed;
}

/** How long a run took in milliseconds, if the job said when it began and ended. */
export const took = (run: Pick<MonitorRun, 'startedAt' | 'endedAt'>): number | undefined =>
	run.startedAt && run.endedAt ? Date.parse(run.endedAt) - Date.parse(run.startedAt) : undefined;

export type Agreement = 'differ' | 'alone' | 'unknown' | 'quiet' | 'agree';

/**
 * Whether a monitor and the tool it came from say the same. Two different answers need two minutes to count. A tool
 * only tells Firstline when something goes down or comes back, so one that's quiet has nothing to complain about. A
 * monitor that's down is then alone with that.
 */
export function agreement(c: Comparison): Agreement {
	if (c.differSince) return 'differ';
	if (c.noReport || c.state === 'unknown') return 'unknown';
	if (!c.other || c.other.state === 'unknown') return c.state === 'ok' ? 'quiet' : 'alone';
	return c.other.state === c.state ? 'agree' : 'unknown';
}
