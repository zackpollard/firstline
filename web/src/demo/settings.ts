import type { Settings } from './db.ts';
import { Refusal } from './world.ts';

const ranges: Record<string, [number, number]> = {
	historyDays: [7, 365],
	graceSeconds: [0, 86_400],
	groupSeconds: [0, 86_400],
	reopenSeconds: [0, 604_800],
	resolveSeconds: [0, 86_400],
	unresolvedMinutes: [0, 10_080],
	remindMinutes: [0, 1_440],
	maxConcurrent: [1, 20],
	maxMinutes: [1, 1_440],
	maxActions: [0, 1_000],
	alertDays: [1, 3_650],
	outputDays: [1, 3_650]
};

/** Changes one section the way the server does: what's left out stays, and unknown or wrong values are refused. */
export function changeSettings(settings: Settings, section: string, changes: object): Settings {
	if (!(section in settings)) throw new Refusal(422, "doesn't exist", 'section');
	const now = settings[section as keyof Settings] as object;
	for (const [name, value] of Object.entries(changes)) {
		const refuse = (message: string) => new Refusal(422, message, name);
		if (!(name in now)) throw new Refusal(422, `json: unknown field "${name}"`);
		const range = ranges[name];
		if (range && (typeof value !== 'number' || value < range[0] || value > range[1]))
			throw refuse(`must be between ${range[0]} and ${range[1]}`);
		if ((name === 'title' || name === 'model') && !value) throw refuse('is required');
		if (name === 'accentColor' && !/^#[0-9a-f]{6}$/i.test(String(value))) throw refuse('must look like #d9480f');
		if (name === 'maxCostUsd' && Number(value) < 0) throw refuse("can't be negative");
	}
	return { ...settings, [section]: { ...now, ...changes } };
}
