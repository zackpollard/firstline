import type { AppRead, Check, CheckSettings, Monitor, MonitorBody, MonitorConfig } from '#lib/api/index.ts';
import { plural, spokenDuration } from '#lib/format.ts';
import { problemKeySeparator } from './checks.ts';

export type Kind = Monitor['kind'];

/** How the form holds what an app report reads out of an answer. `only` and `except` keep one text per field, as `PairsInput` does. */
export interface ReadValues {
	list: string;
	text: string[];
	only: Record<string, string>;
	except: Record<string, string>;
	id: string[];
	link: string;
}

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
	config: Required<
		Omit<MonitorConfig, 'certDaysLeft' | 'certWarnDays' | 'heartbeatGraceSeconds' | 'ignoreUnfinished' | 'read'>
	> & {
		certDaysLeft: number | null;
		certWarnDays: number | null;
		heartbeatGraceSeconds: number | null;
		/** Null when nobody has said, which only older heartbeats have. */
		ignoreUnfinished: boolean | null;
		read: ReadValues;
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
	{ value: 'ping', label: 'Ping', help: 'Checks that a machine answers at all.' },
	{ value: 'app', label: 'App report', help: 'Calls a named request and reads the problems out of its answer.' }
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
			request: config.request ?? '',
			read: readValues(config.read),
			help: config.help ?? '',
			schedule: config.schedule ?? '',
			timezone: config.timezone ?? '',
			ignoreUnfinished: config.ignoreUnfinished ?? null,
			heartbeatGraceSeconds: config.heartbeatGraceSeconds ?? (monitor ? 0 : 3600)
		}
	};
}

/** The form's shape of what an app report reads, from what the API keeps. */
function readValues(read: AppRead | undefined): ReadValues {
	const texts = (fields: AppRead['only']) =>
		Object.fromEntries(Object.entries(fields ?? {}).map(([field, values]) => [field, values.join(', ')]));
	return {
		list: read?.list ?? '',
		text: read?.text ?? [],
		only: texts(read?.only),
		except: texts(read?.except),
		id: read?.id ?? [],
		link: read?.link ?? ''
	};
}

/**
 * What the API keeps of what an app report reads, without the parts that are empty. A field of `only`
 * or `except` whose text is still what the original's values join to sends them as they were: the server counts
 * values exactly, so a comma inside one, or one of only spaces, must survive an untouched save.
 */
function readBody(read: ReadValues, original?: AppRead): AppRead {
	const fields = (filter: 'only' | 'except') =>
		Object.fromEntries(
			Object.entries(read[filter]).flatMap(([field, text]) => {
				const name = field.trim();
				const before = original?.[filter]?.[name];
				if (before && text === before.join(', ')) return [[name, before] as [string, string[]]];
				const values = text
					.split(',')
					.map((value) => value.trim())
					.filter(Boolean);
				return values.length ? [[name, values] as [string, string[]]] : [];
			})
		);
	const only = fields('only');
	const except = fields('except');
	return {
		...(read.list.trim() && { list: read.list.trim() }),
		...(read.text.length && { text: read.text }),
		...(Object.keys(only).length && { only }),
		...(Object.keys(except).length && { except }),
		...(read.id.length && { id: read.id }),
		...(read.link.trim() && { link: read.link.trim() })
	};
}

/** How often a kind usually runs: jobs once a day, an app report every 10 minutes, everything else every minute. */
export const usualInterval = (kind: Kind) => (kind === 'heartbeat' ? 86_400 : kind === 'app' ? 600 : kind === 'dns' ? 300 : 60);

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
	ping: ['hostname'],
	app: ['request', 'read', 'help', 'expectStatus']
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

/**
 * The request body, with only the settings that this kind of monitor uses and that aren't empty.
 * `original` is the monitor being edited: what it had is sent back as it was, so an untouched save
 * changes nothing.
 */
export function monitorBody(values: MonitorValues, check?: CheckSettings, original?: Monitor): MonitorBody {
	const heartbeat = values.kind === 'heartbeat';
	const scheduled = heartbeat && values.when === 'schedule';
	const config = Object.fromEntries(
		used[values.kind].flatMap((name): [string, unknown][] => {
			// An app report always has its read, even with every part empty: the server refuses one without.
			if (name === 'read') return [['read', readBody(values.config.read, original?.config.read)]];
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
		...(heartbeat ? { slug: values.slug.trim() } : values.kind === 'app' ? {} : { runnerId: values.runnerId }),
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
		case 'app':
			return config.request ?? '';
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
	if (values.kind === 'app') {
		// Under an hour a problem has to be in two answers in a row. The monitor's own check fires on failures,
		// and an app report never looks again early, so that is (misses - 1) intervals after the first.
		const counts = interval < 3600 ? 'A problem counts once two answers in a row have it.' : 'A problem counts at once.';
		const fires =
			misses <= 1
				? "If the app doesn't answer, it fires the first time."
				: `If the app doesn't answer, it fires after ${plural(misses, 'failure')} in a row, so ${lengthOf((misses - 1) * interval)} after the first.`;
		return `It asks every ${each(interval)}. ${counts} ${fires}`;
	}
	const every = `It looks every ${each(interval)}`;
	if (misses <= 1) return `${every} and fires the first time something is wrong.`;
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
	/** The problems of an app report that fire and aren't muted. */
	problems: number;
	/** What the row that says how much was left out says, while it fires. Otherwise empty. */
	more: string;
}

/** The externalKey of an app report's problem checks begins with this, then the problem's key. */
export const problemKeyPrefix = (monitorId: string) => `${monitorId}${problemKeySeparator}`;

/** The key of the row that says how much an answer left out (domain.MoreKey); a problem's own key is 16 hex characters. */
export const moreKey = 'more';

/**
 * How many problems an app report has. If `more` says that something was left out, there can be others.
 * On its own that isn't a problem: entries that nobody looked at may all be fine.
 */
export const problemCount = (count: number, more: string) =>
	more ? (count ? `at least ${plural(count, 'problem')}` : more) : plural(count, 'problem');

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

/**
 * The state a monitor's row is filtered and sorted by. An app report whose problems fire and
 * aren't muted counts as firing, whatever its own check says; so does one where only the row that
 * says how much was left out fires.
 */
export const stateOf = ({ monitor, check, problems, more }: MonitorRow): MonitorState =>
	monitor.enabled ? (problems > 0 || more ? 'firing' : (check?.state ?? 'unknown')) : 'off';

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
