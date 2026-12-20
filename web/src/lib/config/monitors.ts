import { ApiError, type CheckSettings, type Monitor, type MonitorBody, type MonitorConfig } from '#lib/api/index.ts';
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
	config: Required<Omit<MonitorConfig, 'certDaysLeft' | 'heartbeatGraceSeconds'>> & {
		certDaysLeft: number | null;
		heartbeatGraceSeconds: number | null;
	};
}

export const kinds: { value: Kind; label: string; help: string }[] = [
	{
		value: 'heartbeat',
		label: 'Heartbeat',
		help: 'A job calls an address when it finishes. Silence means trouble. For backups and scripts.'
	},
	{ value: 'http', label: 'Website', help: 'Opens an address and checks the answer, and the certificate if you like.' },
	{ value: 'tcp', label: 'Port', help: 'Checks that something accepts connections, such as a database or SSH.' },
	{ value: 'dns', label: 'DNS', help: 'Looks up a name and checks that it resolves.' }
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
		config: {
			url: config.url ?? '',
			method: config.method ?? 'GET',
			headers: config.headers ?? {},
			expectStatus: config.expectStatus ?? [],
			expectBody: config.expectBody ?? '',
			noRedirects: config.noRedirects ?? false,
			skipTlsVerify: config.skipTlsVerify ?? false,
			certDaysLeft: config.certDaysLeft || null,
			address: config.address ?? '',
			hostname: config.hostname ?? '',
			recordType: config.recordType ?? 'A',
			resolver: config.resolver ?? '',
			expectRecord: config.expectRecord ?? '',
			heartbeatGraceSeconds: config.heartbeatGraceSeconds ?? (monitor ? 0 : 3600)
		}
	};
}

/** How often a kind usually runs: jobs once a day, everything else every minute. */
export const usualInterval = (kind: Kind) => (kind === 'heartbeat' ? 86_400 : kind === 'dns' ? 300 : 60);

const used: Record<Kind, (keyof MonitorConfig)[]> = {
	heartbeat: ['heartbeatGraceSeconds'],
	http: ['url', 'method', 'headers', 'expectStatus', 'expectBody', 'noRedirects', 'skipTlsVerify', 'certDaysLeft'],
	tcp: ['address'],
	dns: ['hostname', 'recordType', 'resolver', 'expectRecord']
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

/** The request body, with only the settings that this kind of monitor uses and that aren't empty. */
export function monitorBody(values: MonitorValues, check?: CheckSettings): MonitorBody {
	const config = Object.fromEntries(
		used[values.kind].flatMap((name) => {
			const value = values.config[name];
			const empty = !value || (Array.isArray(value) ? !value.length : typeof value === 'object' && !Object.keys(value).length);
			return empty ? [] : [[name, typeof value === 'string' && !exact.has(name) ? value.trim() : value]];
		})
	);
	return {
		kind: values.kind,
		name: values.name.trim(),
		enabled: values.enabled,
		config,
		intervalSeconds: values.intervalSeconds ?? 0,
		timeoutSeconds: values.timeoutSeconds ?? 0,
		failuresToFire: values.failuresToFire ?? usualFailures(values.kind),
		...(check && Object.keys(check).length && { check })
	};
}

/**
 * The server names a monitor's settings without the `config` around them: "url", not "config.url".
 * This puts its errors where the form's fields are.
 */
export function placeErrors(error: unknown): unknown {
	if (!(error instanceof ApiError)) return error;
	const names = new Set<string>(Object.values(used).flat());
	const fields = Object.fromEntries(
		Object.entries(error.fields).map(([path, text]) => [names.has(path) ? `config.${path}` : path, text])
	);
	return new ApiError(error.status, error.message, fields, { cause: error });
}

/** What a monitor looks at, in a few words. */
export function target(monitor: Pick<Monitor, 'kind' | 'config' | 'intervalSeconds'>): string {
	const { config } = monitor;
	switch (monitor.kind) {
		case 'heartbeat':
			return `A ping every ${each(monitor.intervalSeconds)}`;
		case 'http':
			return config.url ?? '';
		case 'tcp':
			return config.address ?? '';
		case 'dns':
			return `${config.recordType ?? 'A'} record of ${config.hostname ?? ''}`;
	}
}

/** "day" for 86400, "5 minutes" for 300: what goes after "every". */
export function each(seconds: number): string {
	const spoken = spokenDuration(seconds);
	return spoken.startsWith('1 ') ? spoken.slice(2) : spoken;
}

/** In one sentence, when this monitor says that something is wrong. */
export function whenItFires(values: Pick<MonitorValues, 'kind' | 'intervalSeconds' | 'failuresToFire' | 'config'>): string {
	const interval = values.intervalSeconds ?? 0;
	if (!interval) return '';
	const misses = values.failuresToFire ?? usualFailures(values.kind);
	if (values.kind === 'heartbeat') {
		const silence = `It fires when ${lengthOf(interval * misses + (values.config.heartbeatGraceSeconds ?? 0))} pass without a ping`;
		return misses > 1
			? `${silence}, or when the job reports ${plural(misses, 'failure')} in a row.`
			: `${silence}, or as soon as the job reports a failure.`;
	}
	const every = `It looks every ${each(interval)}`;
	if (misses <= 1) return `${every} and fires the first time something is wrong.`;
	const after = (misses - 1) * interval;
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
