import type { Settings } from './db.ts';

/** What a section starts with, and what any field goes back to that isn't sent. */
const defaults: Omit<Settings, 'managed'> = {
	statusPage: {
		...{ title: 'Status', description: '', logoUrl: '', supportUrl: '', accentColor: '#d9480f', timezone: 'UTC' },
		...{ historyDays: 90, showUptime: true, subscriptions: false, neverSay: [], privateMatches: [] }
	},
	correlation: { graceSeconds: 60, groupSeconds: 300, reopenSeconds: 900, resolveSeconds: 300, unmapped: 'incident' },
	paging: { onOpenSeverity: 'auto', alwaysSeverity: 'critical', unresolvedMinutes: 60, remindMinutes: 30 },
	responder: {
		...{
			enabled: false,
			web: true,
			engine: 'claude-code',
			model: 'sonnet',
			mode: 'observe',
			minSeverity: 'minor',
			maxConcurrent: 3
		},
		...{ maxMinutes: 60, maxActions: 20, maxCostUsd: 0, instructions: '' }
	},
	publish: { targets: [] },
	retention: { alertDays: 90, outputDays: 90 }
};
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

/** Replaces one section the way the server does: what's left out goes back to its default, and wrong values are refused. */
export function changeSettings(settings: Settings, section: string, changes: object): Settings {
	if (!(section in defaults)) throw new Refusal(422, "doesn't exist", 'section');
	if (settings.managed[section]) throw new Refusal(409, 'this comes from your config files, so change it there');
	const now = defaults[section as keyof typeof defaults] as object;
	// An empty value is as good as none.
	const sent = Object.fromEntries(Object.entries(changes).filter(([, value]) => value !== null));
	for (const [name, value] of Object.entries(sent)) {
		const refuse = (message: string) => new Refusal(422, message, name);
		if (!(name in now)) throw new Refusal(422, `json: unknown field "${name}"`);
		const range = ranges[name];
		if (range && (typeof value !== 'number' || value < range[0] || value > range[1]))
			throw refuse(`must be between ${range[0]} and ${range[1]}`);
		if ((name === 'title' || name === 'model') && !value) throw refuse('is required');
		if (name === 'accentColor' && !/^#[0-9a-f]{6}$/i.test(String(value))) throw refuse('must look like #d9480f');
		if (name === 'maxCostUsd' && Number(value) < 0) throw refuse("can't be negative");
	}
	return { ...settings, [section]: { ...now, ...sent } };
}
