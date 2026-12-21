import type { Run, ToolCall } from '#lib/api/index.ts';
import { listed, plural } from '#lib/format.ts';
import type { Shape, Tone } from '#lib/words.ts';

/** What the responder is doing on one incident, as a person would put it. */
export interface Doing {
	state: 'none' | 'queued' | 'retrying' | 'working' | 'waiting' | 'standing-by' | 'handed-over' | 'done' | 'stopped';
	/** It can't go on, or not all the way, until a person does something. */
	needsPerson: boolean;
	says: string;
	detail: string;
	shape: Shape;
	tone: Tone;
}

export interface Around {
	/** Its calls that wait for a yes or a no. */
	approvals?: readonly Pick<ToolCall, 'tool'>[];
	/** How many of its questions nobody has answered. */
	questions?: number;
	/** What it's running right now, such as "docker_logs on atlas". */
	running?: string | undefined;
	now?: number;
	/** Whoever is looking can give it what it asks for. Others read that it waits for someone else. */
	mine?: boolean;
}

/**
 * Puts a run into words. A run that's working can have asked for something at the same time, and then
 * both matter: that it's busy, and that it's waiting.
 */
export function doing(
	run: Run | undefined,
	{ approvals = [], questions = 0, running, now = Date.now(), mine = true }: Around = {}
): Doing {
	if (!run) {
		return {
			state: 'none',
			needsPerson: false,
			says: 'Not on this incident',
			detail: 'Nobody looks into this unless a person does.',
			shape: 'dash',
			tone: 'idle'
		};
	}
	const asks = [
		...(approvals.length
			? [
					`a yes or no to ${listed([...new Set(approvals.map((c) => (c.tool === 'propose_change' ? 'the proposed change' : c.tool)))])}`
				]
			: []),
		...(questions ? [questions === 1 ? 'an answer' : `${questions} answers`] : [])
	].join(' and ');

	const whom = mine ? 'you' : 'a person';

	switch (run.status) {
		case 'queued':
			if (run.failures > 0) {
				const due = run.nextAt !== null && Date.parse(run.nextAt) > now;
				return {
					state: 'retrying',
					needsPerson: false,
					says: due ? 'Trying again shortly' : 'Trying again',
					detail: run.error ? `The last try failed: ${run.error}` : `The last ${plural(run.failures, 'try', 'tries')} failed.`,
					shape: 'warn',
					tone: 'warn'
				};
			}
			return {
				state: 'queued',
				needsPerson: false,
				says: 'Queued',
				detail: 'It starts in a moment, or when it has finished with another incident.',
				shape: 'step0',
				tone: 'idle'
			};
		case 'working': {
			const busy = running ? `Running ${running}.` : 'Working out the next step.';
			return {
				state: 'working',
				needsPerson: asks !== '',
				says: asks ? `Working, and waiting for ${whom}` : 'Working',
				detail: asks ? `${busy} It also needs ${asks}.` : busy,
				shape: 'live',
				tone: 'work'
			};
		}
		case 'waiting':
			if (asks) {
				return {
					state: 'waiting',
					needsPerson: true,
					says: `Waiting for ${whom}`,
					detail: `It needs ${asks}.`,
					shape: 'hold',
					tone: 'call'
				};
			}
			return {
				state: 'standing-by',
				needsPerson: false,
				says: mine ? 'Waiting, but not for you' : 'Waiting, but not for anyone',
				detail: 'It carries on when a check changes, when its own reminder is due, or when someone writes to it.',
				shape: 'hold',
				tone: 'idle'
			};
		case 'handed_over':
			return {
				state: 'handed-over',
				needsPerson: true,
				says: 'Handed over to a person',
				detail: run.error || 'It stopped and left this to people.',
				shape: 'flag',
				tone: 'warn'
			};
		case 'done':
			return {
				state: 'done',
				needsPerson: false,
				says: 'Finished',
				detail: 'It has nothing left to do here.',
				shape: 'ok',
				tone: 'ok'
			};
		case 'stopped':
			return {
				state: 'stopped',
				needsPerson: false,
				says: 'Stopped by a person',
				detail: 'Nobody looks into this unless a person does.',
				shape: 'cross',
				tone: 'idle'
			};
	}
}

/** One limit of a run, and how much of it is used. `max` is null when there's no limit. */
export interface Usage {
	label: string;
	used: number;
	max: number | null;
	says: string;
	/** At least four fifths of it is gone. */
	nearly: boolean;
}

export function usage(
	run: Pick<Run, 'activeMs' | 'actions' | 'costUsd'>,
	limits: { maxMinutes: number; maxActions: number; maxCostUsd: number } | undefined
): Usage[] {
	const minutes = Math.floor(run.activeMs / 60_000);
	const row = (label: string, used: number, max: number | null | undefined, show: (n: number) => string): Usage => ({
		label,
		used,
		max: max ?? null,
		says: typeof max === 'number' ? `${show(used)} of ${show(max)}` : show(used),
		nearly: typeof max === 'number' && max > 0 && used / max >= 0.8
	});
	const dollars = (n: number) => `$${n.toFixed(2)}`;
	return [
		row('Minutes worked', minutes, limits?.maxMinutes, String),
		row('Actions taken', run.actions, limits?.maxActions, String),
		row('Cost', run.costUsd, limits?.maxCostUsd || null, dollars)
	];
}
