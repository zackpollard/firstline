import type { Check, CheckEdit, Component } from '#lib/api/index.ts';

const wordsOf = (text: string) =>
	text
		.normalize('NFKD')
		.replace(/[\u0300-\u036f]/g, '')
		.toLowerCase()
		.split(/[^a-z0-9]+/)
		.filter(Boolean);

/**
 * The component a check is probably about, going by the words in its name and labels: "photos-db port"
 * is Photos. The most specific one wins, and nothing is suggested when it's a guess between two.
 */
export function likelyComponent(check: Pick<Check, 'name' | 'labels'>, components: readonly Component[]): Component | undefined {
	const search = (text: string[]) => {
		const words = new Set(text.flatMap(wordsOf));
		const found = components
			.map((component) => ({ component, name: wordsOf(component.name) }))
			.filter(({ name }) => name.length && name.every((word) => words.has(word)))
			.toSorted((a, b) => b.name.join('').length - a.name.join('').length);
		const [best, next] = found;
		return best && (!next || best.name.length > next.name.length) ? best.component : undefined;
	};
	return search([check.name]) ?? search(Object.values(check.labels));
}

export type StateFilter = '' | Check['state'] | 'muted';
export interface CheckFilter {
	search: string;
	state: StateFilter;
	source: string;
	component: string;
}

/** The filter in the page's address, so it can be linked to and survives a reload. */
export function readFilter(params: Pick<URLSearchParams, 'get'>): CheckFilter {
	const state = params.get('state') ?? '';
	return {
		search: params.get('search') ?? '',
		state: (['ok', 'firing', 'unknown', 'muted'].includes(state) ? state : '') as StateFilter,
		source: params.get('source') ?? '',
		component: params.get('component') ?? ''
	};
}

export function writeFilter(filter: object): string {
	const set = Object.entries(filter).filter(([, value]) => value) as [string, string][];
	return set.length ? `?${new URLSearchParams(set)}` : '';
}

export function filterChecks(checks: readonly Check[], filter: CheckFilter): Check[] {
	const words = filter.search.toLowerCase().split(/\s+/).filter(Boolean);
	return checks.filter((check) => {
		if (filter.source && check.sourceId !== filter.source) return false;
		if (filter.component && check.componentId !== (filter.component === 'none' ? null : filter.component)) return false;
		if (filter.state === 'muted' ? !check.muted : filter.state && check.state !== filter.state) return false;
		const text = `${check.name} ${check.summary} ${Object.entries(check.labels).flat().join(' ')}`.toLowerCase();
		return words.every((word) => text.includes(word));
	});
}

/** Whether Firstline made it by itself, for a certificate or a runner's connection. The key of a monitor's check has no colon. */
export const madeByUs = (check: Pick<Check, 'sourceId' | 'externalKey'>) =>
	check.sourceId === 'src_builtin' && check.externalKey.includes(':');

/** A problem's check key is its monitor's id, this, then the problem's key (domain.ProblemSuffix). */
export const problemKeySeparator = ':problem:';

/**
 * The app report behind a check, when the check is one of its problems, worked out from the key.
 * Display only: the server is the one that knows whether the monitor and the problem are really there.
 */
export function problemOf(check: Pick<Check, 'sourceId' | 'externalKey'>): { monitorId: string; key: string } | undefined {
	if (check.sourceId !== 'src_builtin') return undefined;
	const at = check.externalKey.indexOf(problemKeySeparator);
	if (at <= 0) return undefined;
	return { monitorId: check.externalKey.slice(0, at), key: check.externalKey.slice(at + problemKeySeparator.length) };
}

/** Trouble first, then by name, the way a person would look for something to fix. */
export function byTrouble(checks: readonly Check[]): Check[] {
	const rank = (c: Check) => (c.muted ? 3 : c.state === 'firing' ? 0 : c.state === 'unknown' ? 1 : 2);
	return checks.toSorted((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name, undefined, { numeric: true }));
}

/** What a firing check means for its component, or what it would mean. */
export function effectiveImpact(check: Pick<Check, 'impact' | 'reportedImpact'>): Check['reportedImpact'] {
	return check.impact ?? check.reportedImpact;
}

/** Why a firing check doesn't count, when it doesn't. */
export function whyIgnored(check: Check): string | undefined {
	if (check.muted) return 'Muted';
	if (effectiveImpact(check) === 'none') return 'Set to have no impact';
	if (check.suppressedBy) return 'In maintenance';
	return undefined;
}

/** The form for one check. */
export interface CheckValues {
	name: string;
	componentId: string | null;
	impact: NonNullable<CheckEdit['impact']>;
	graceSeconds: number | null;
	muted: boolean;
}

/**
 * Only what changed in the form. Rules and other people may change the rest while it's open, and sending
 * everything back would undo that. A check from config files takes nothing but a mute.
 */
export function checkEdit(before: CheckValues, after: CheckValues): CheckEdit {
	return {
		...(after.name !== before.name && { name: after.name }),
		...(after.componentId !== before.componentId && { componentId: after.componentId ?? '' }),
		...(after.impact !== before.impact && { impact: after.impact }),
		...(after.graceSeconds !== before.graceSeconds && { graceSeconds: after.graceSeconds ?? -1 }),
		...(after.muted !== before.muted && { muted: after.muted })
	};
}

/** The form for several checks at once, where a field can be left as it is. */
export interface BulkValues {
	changeComponent: 'keep' | 'set' | 'none';
	componentId: string | null;
	impact: 'keep' | NonNullable<CheckEdit['impact']>;
	grace: 'keep' | 'usual' | 'set';
	graceSeconds: number | null;
	muted: 'keep' | 'yes' | 'no';
}

/** Only what was chosen goes into the request, so everything else stays different between the checks. */
export function bulkEdit(values: BulkValues): CheckEdit {
	return {
		...(values.changeComponent !== 'keep' && {
			componentId: values.changeComponent === 'none' ? '' : (values.componentId ?? '')
		}),
		...(values.impact !== 'keep' && { impact: values.impact }),
		...(values.grace !== 'keep' && { graceSeconds: values.grace === 'usual' ? -1 : (values.graceSeconds ?? -1) }),
		...(values.muted !== 'keep' && { muted: values.muted === 'yes' })
	};
}
