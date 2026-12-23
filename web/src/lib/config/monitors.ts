import type { Check, CheckSettings, Monitor, MonitorBody, MonitorConfig } from '#lib/api/index.ts';
import { plural, spokenDuration } from '#lib/format.ts';

export type Kind = Monitor['kind'];

/** Everything the form can hold, for any kind. `monitorBody` keeps what the chosen kind uses. */
export interface MonitorValues {
	kind: Kind;
	name: string;
	intervalSeconds: number | null;
	timeoutSeconds: number | null;
	failuresToFire: number | null;
	enabled: boolean;
	/** Whether a heartbeat goes by its interval or by its schedule. */
	when: 'every' | 'schedule';
	slug: string;
	/** Empty for Firstline itself. */
	runnerId: string;
	config: Required<Omit<MonitorConfig, 'certDaysLeft' | 'certWarnDays' | 'heartbeatGraceSeconds' | 'ignoreUnfinished'>> & {
		certDaysLeft: number | null;
		certWarnDays: number | null;
		heartbeatGraceSeconds: number | null;
		/** Null when nobody has said, which only older heartbeats have. */
		ignoreUnfinished: boolean | null;
	};
}

export const kinds: { value: Kind; label: string; help: string }[] = [
	{
		value: 'heartbeat',
		label: 'Heartbeat',
		help: 'A job calls an address when it finishes. Silence means trouble. For backups and scripts.'
	},
	{ value: 'http', label: 'Website', help: 'Opens an address and checks the answer and the certificate.' },
	{ value: 'tcp', label: 'Port', help: 'Checks that something accepts connections, such as a database or SSH.' },
	{ value: 'dns', label: 'DNS', help: 'Looks up a name and checks that it resolves.' },
	{ value: 'ping', label: 'Ping', help: 'Checks that a machine answers at all.' }
];

export const recordTypes = ['A', 'AAAA', 'CNAME', 'MX', 'TXT'].map((value) => ({ value, label: value }));

/** What the form starts with: an existing monitor, or a new one. */
export function monitorValues(monitor?: Monitor): MonitorValues {
	const config = monitor?.config ?? {};
	return {
		kind: monitor?.kind ?? 'heartbeat',
		name: monitor?.name ?? '',
		intervalSeconds: monitor?.intervalSeconds ?? 86_400,
		timeoutSeconds: monitor?.timeoutSeconds ?? 10,
		failuresToFire: monitor?.failuresToFire ?? null,
		enabled: monitor?.enabled ?? true,
		when: config.schedule ? 'schedule' : 'every',
		slug: monitor?.slug ?? '',
		runnerId: monitor?.runnerId ?? '',
		config: {
			url: config.url ?? '',
			method: config.method ?? 'GET',
			headers: config.headers ?? {},
			expectStatus: config.expectStatus ?? [],
			expectBody: config.expectBody ?? '',
			noRedirects: config.noRedirects ?? false,
			skipTlsVerify: config.skipTlsVerify ?? false,
			certDaysLeft: config.certDaysLeft || null,
			certWarnDays: config.certWarnDays ?? null,
			address: config.address ?? '',
			hostname: config.hostname ?? '',
			recordType: config.recordType ?? 'A',
			resolver: config.resolver ?? '',
			expectRecord: config.expectRecord ?? '',
			schedule: config.schedule ?? '',
			timezone: config.timezone ?? '',
			ignoreUnfinished: config.ignoreUnfinished ?? null,
			heartbeatGraceSeconds: config.heartbeatGraceSeconds ?? (monitor ? 0 : 3600)
		}
	};
}

/** How often a kind usually runs: jobs once a day, everything else every minute. */
export const usualInterval = (kind: Kind) => (kind === 'heartbeat' ? 86_400 : kind === 'dns' ? 300 : 60);

const used: Record<Kind, (keyof MonitorConfig)[]> = {
	heartbeat: ['heartbeatGraceSeconds', 'schedule', 'timezone', 'ignoreUnfinished'],
	http: [
		'url',
		'method',
		'headers',
		'expectStatus',
		'expectBody',
		'noRedirects',
		'skipTlsVerify',
		'certDaysLeft',
		'certWarnDays'
	],
	tcp: ['address'],
	dns: ['hostname', 'recordType', 'resolver', 'expectRecord'],
	ping: ['hostname']
};

/** A heartbeat has its extra time: once that has passed, waiting for another miss only hides it. Others get a second try. */
export const usualFailures = (kind: Kind) => (kind === 'heartbeat' ? 1 : 2);

/** Text that's compared with an answer, where spaces may matter. */
const exact = new Set<keyof MonitorConfig>(['expectBody', 'expectRecord']);

/** The same monitor, on or off. Everything else goes back exactly as it was. */
export function switched(monitor: Monitor, enabled: boolean): MonitorBody {
	const { kind, name, config, intervalSeconds, timeoutSeconds, failuresToFire } = monitor;
	return { kind, name, config, intervalSeconds, timeoutSeconds, failuresToFire, enabled };
}

/** Whether an address has a certificate that somebody checks. */
export const securely = ({ url, skipTlsVerify }: Pick<MonitorValues['config'], 'url' | 'skipTlsVerify'>) =>
	/^\s*https:/i.test(url) && !skipTlsVerify;

/** The request body, with only the settings that this kind of monitor uses and that aren't empty. */
export function monitorBody(values: MonitorValues, check?: CheckSettings): MonitorBody {
	const heartbeat = values.kind === 'heartbeat';
	const scheduled = heartbeat && values.when === 'schedule';
	const config = Object.fromEntries(
		used[values.kind].flatMap((name): [string, unknown][] => {
			const value = values.config[name];
			if (!scheduled && (name === 'schedule' || name === 'timezone')) return [];
			// The form no longer shows this one then, and the server would refuse it.
			if (name === 'certWarnDays' && (values.config.certDaysLeft || (value && !securely(values.config)))) return [];
			// No days at all is how somebody turns the warning off. Left out, the other one stays as it's stored.
			if ((name === 'certWarnDays' && value === 0) || (name === 'ignoreUnfinished' && value === false)) return [[name, value]];
			const empty = !value || (Array.isArray(value) ? !value.length : typeof value === 'object' && !Object.keys(value).length);
			return empty ? [] : [[name, typeof value === 'string' && !exact.has(name) ? value.trim() : value]];
		})
	);
	return {
		kind: values.kind,
		name: values.name.trim(),
		enabled: values.enabled,
		config,
		intervalSeconds: scheduled ? 0 : (values.intervalSeconds ?? 0),
		timeoutSeconds: values.timeoutSeconds ?? 0,
		failuresToFire: values.failuresToFire ?? usualFailures(values.kind),
		...(heartbeat ? { slug: values.slug.trim() } : { runnerId: values.runnerId }),
		...(check && Object.keys(check).length && { check })
	};
}

/** What a monitor looks at, in a few words. */
export function target(monitor: Pick<Monitor, 'kind' | 'config' | 'intervalSeconds'>): string {
	const { config } = monitor;
	switch (monitor.kind) {
		case 'heartbeat':
			return config.schedule
				? `A report on the schedule ${config.schedule}, ${config.timezone || 'UTC'}`
				: `A report every ${each(monitor.intervalSeconds)}`;
		case 'http':
			return config.url ?? '';
		case 'tcp':
			return config.address ?? '';
		case 'dns':
			return `${config.recordType ?? 'A'} record of ${config.hostname ?? ''}`;
		case 'ping':
			return config.hostname ?? '';
	}
}

/** "day" for 86400, "5 minutes" for 300: what goes after "every". */
export function each(seconds: number): string {
	const spoken = spokenDuration(seconds);
	return spoken.startsWith('1 ') ? spoken.slice(2) : spoken;
}

/** In one sentence, when this monitor says that something is wrong. */
export function whenItFires(
	values: Pick<MonitorValues, 'kind' | 'intervalSeconds' | 'failuresToFire' | 'when' | 'config'>
): string {
	const interval = values.intervalSeconds ?? 0;
	const schedule = values.kind === 'heartbeat' && values.when === 'schedule';
	// What the server makes of none at all.
	const grace = values.config.heartbeatGraceSeconds || (schedule ? 3600 : 0);
	if (!interval && !schedule) return '';
	const misses = values.failuresToFire ?? usualFailures(values.kind);
	if (values.kind === 'heartbeat') {
		const silence = !schedule
			? `It fires when ${lengthOf(interval * misses + grace)} pass without a report`
			: misses > 1
				? `It fires when it misses ${misses} runs of its schedule in a row`
				: `It fires when a run on its schedule is ${lengthOf(grace)} late`;
		const failure =
			misses > 1 ? `when the job reports ${plural(misses, 'failure')} in a row` : 'as soon as the job reports a failure';
		const hangs = values.config.ignoreUnfinished
			? "A run that starts and doesn't finish only shows when the next report is missed."
			: `A run that starts and doesn't finish within ${lengthOf(grace || interval)} is a failure too.`;
		return `${silence}, or ${failure}. ${hangs}`;
	}
	const every = `It looks every ${each(interval)}`;
	if (misses <= 1) return `${every} and fires the first time something is wrong.`;
	// Only the second look comes sooner.
	const after = Math.min(interval, 60, Math.max(10, Math.floor(interval / 3))) + (misses - 2) * interval;
	return `${every} and fires after ${plural(misses, 'failure')} in a row, so ${lengthOf(after)} after the first.`;
}

/** Any length in words: "1 day and 1 hour". `spokenDuration` would say "25 hours" or "90000 seconds". */
export function lengthOf(seconds: number): string {
	const parts = [
		[86_400, 'day'],
		[3600, 'hour'],
		[60, 'minute'],
		[1, 'second']
	] as const;
	const said: string[] = [];
	let left = Math.round(seconds);
	for (const [size, name] of parts) {
		const count = Math.floor(left / size);
		if (!count) continue;
		said.push(plural(count, name));
		left -= count * size;
		if (said.length === 2) break;
	}
	return said.join(' and ') || '0 seconds';
}

/** A monitor with what the lists need to know about it. */
export interface MonitorRow {
	monitor: Monitor;
	check: Check | undefined;
	/** The name of its component, or empty. */
	component: string;
}

export type MonitorState = '' | Check['state'] | 'off' | 'comparing';
export interface MonitorFilter {
	search: string;
	state: MonitorState;
	kind: '' | Kind;
}

/** The filter in the page's address, so it can be linked to and survives a reload. */
export function readMonitorFilter(params: Pick<URLSearchParams, 'get'>): MonitorFilter {
	const state = params.get('state') ?? '';
	const kind = params.get('kind') ?? '';
	return {
		search: params.get('search') ?? '',
		state: (['ok', 'firing', 'unknown', 'off', 'comparing'].includes(state) ? state : '') as MonitorState,
		kind: kinds.find((k) => k.value === kind)?.value ?? ''
	};
}

const stateOf = ({ monitor, check }: MonitorRow): MonitorState => (monitor.enabled ? (check?.state ?? 'unknown') : 'off');

export function filterMonitors(rows: readonly MonitorRow[], filter: MonitorFilter): MonitorRow[] {
	const words = filter.search.toLowerCase().split(/\s+/).filter(Boolean);
	return rows.filter((row) => {
		if (filter.kind && row.monitor.kind !== filter.kind) return false;
		if (filter.state === 'comparing' ? !row.monitor.comparing : filter.state && stateOf(row) !== filter.state) return false;
		const text = `${row.monitor.name} ${target(row.monitor)} ${row.monitor.slug} ${row.component}`.toLowerCase();
		return words.every((word) => text.includes(word));
	});
}

/** By component, with those in trouble first. Monitors without one come after the rest. */
export function byComponent(rows: readonly MonitorRow[]): MonitorRow[] {
	const rank = (row: MonitorRow) => ['firing', 'unknown', 'ok', 'off'].indexOf(stateOf(row)) + (row.monitor.comparing ? 0.5 : 0);
	const firing = new Set(rows.filter((row) => rank(row) === 0).map((row) => row.component));
	const byName = (a: string, b: string) => a.localeCompare(b, undefined, { numeric: true });
	return rows.toSorted(
		(a, b) =>
			Number(firing.has(b.component)) - Number(firing.has(a.component)) ||
			Number(!a.component) - Number(!b.component) ||
			byName(a.component, b.component) ||
			rank(a) - rank(b) ||
			byName(a.monitor.name, b.monitor.name)
	);
}
