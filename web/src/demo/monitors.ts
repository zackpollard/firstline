import { problemKeyPrefix, target } from '../lib/config/monitors.ts';
import type * as Api from '../lib/api/schema.d.ts';
import type { Check, Db, Monitor } from './db.ts';

const SEC = 1000;
const MIN = 60 * SEC;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

type MakeCheck = (sourceId: string, name: string, extra?: Partial<Check>) => Check;

/** What Firstline watches by itself, and what's still compared with the tool it came from. */
export function addMonitors(db: Db, now: number, check: MakeCheck) {
	const at = (msAgo: number) => new Date(now - msAgo).toISOString();
	const soon = (ms: number) => at(-ms);

	const monitor = (
		id: string,
		kind: Monitor['kind'],
		name: string,
		placed: Partial<Check>,
		config: Monitor['config'],
		values: Partial<Monitor> = {}
	): Monitor => {
		const made = check('builtin', name, { configured: true, externalKey: `mon_${id}`, ...placed });
		const heartbeat = kind === 'heartbeat';
		const it: Monitor = {
			...{ id: `mon_${id}`, kind, name, checkId: made.id, config, slug: '', runnerId: null },
			...{ intervalSeconds: config.schedule ? 0 : 60, timeoutSeconds: 10, failuresToFire: heartbeat ? 1 : 2, failures: 0 },
			...{ enabled: true, managed: false, comparing: false, tokenHint: heartbeat ? '…m2Wd' : '' },
			...{ lastRunAt: at(25 * SEC), lastOkAt: at(25 * SEC), lastError: '', lastLatencyMs: heartbeat ? null : 31 },
			...{
				nextRunAt: soon(35 * SEC),
				cutOffAt: null,
				uncheckedSince: null,
				createdAt: at(200 * DAY),
				updatedAt: at(30 * DAY),
				...values
			}
		};
		db.monitors.push(it);
		return it;
	};
	const certificate = (of: Monitor, days: number) =>
		check('builtin', `Certificate of ${of.name}`, {
			...{ externalKey: `${of.id}:certificate`, configured: true, reportedImpact: 'degraded', labels: { monitor: of.name } },
			summary: `Expires on ${soon(days * DAY).slice(0, 10)}`
		});
	const runs = (of: Monitor, list: (Partial<Api.MonitorRun> & { state: Api.MonitorRun['state'] })[]) => {
		db.monitorRuns[of.id] = list.map((run, i) => ({
			startedAt: null,
			endedAt: null,
			exitCode: null,
			...run,
			id: list.length - i
		}));
	};
	/** The last times that the clock in London showed this, the newest first. */
	const nights = (hour: number, minute: number, count: number) => {
		const last = new Date(now);
		last.setUTCHours(hour, minute, 0, 0);
		if (last.getTime() > now - HOUR) last.setTime(last.getTime() - DAY);
		return Array.from({ length: count }, (_, i) => last.getTime() - i * DAY);
	};
	const iso = (ms: number) => new Date(ms).toISOString();

	// Jobs ------------------------------------------------------------------------

	const backup = nights(2, 30, 34);
	const database = monitor(
		'photos-database',
		'heartbeat',
		'Backup of the photos database',
		{ componentId: 'cmp_backups', impact: 'degraded', summary: 'Last report on time', stateSince: iso(backup[5]!) },
		{ schedule: '30 2 * * *', timezone: 'Europe/London', heartbeatGraceSeconds: 3600 },
		{
			...{ slug: 'photos-database', tokenHint: '…q7Xe' },
			...{ lastRunAt: iso(backup[0]! + 12 * MIN), lastOkAt: iso(backup[0]! + 12 * MIN), nextRunAt: iso(backup[0]! + DAY + HOUR) }
		}
	);
	runs(
		database,
		backup.map((night, i) => {
			const seconds = 11 * 60 + ((i * 53) % 190);
			const began = iso(night + 2 * SEC);
			if (i === 6)
				return {
					...{ state: 'failed' as const, exitCode: 1, startedAt: began, endedAt: iso(night + 41 * SEC) },
					output:
						'Dumping the photos database\npg_dump: error: connection to server at "photos-db" (10.20.0.14), port 5432 failed: Connection refused\n\tIs the server running on that host and accepting TCP/IP connections?\nNothing was uploaded'
				};
			const size = (4.1 - i * 0.012).toFixed(1);
			return {
				...{ state: 'ok' as const, exitCode: 0, startedAt: began, endedAt: iso(night + seconds * SEC) },
				output: `Dumping the photos database\nWrote ${size} GB, ${(Number(size) * 0.3).toFixed(1)} GB compressed\nUploaded it in 3m ${10 + ((i * 7) % 45)}s\nKept 14 daily, 8 weekly and 6 monthly copies`
			};
		})
	);

	const search = monitor(
		'search-index',
		'heartbeat',
		'Search index of Files',
		{ componentId: 'cmp_files', impact: 'none' },
		{ heartbeatGraceSeconds: 1800 },
		{ intervalSeconds: 3600, lastRunAt: at(51 * MIN), lastOkAt: at(51 * MIN), nextRunAt: soon(39 * MIN) }
	);
	runs(search, [
		{ state: 'running', startedAt: at(4 * MIN) },
		...Array.from({ length: 30 }, (_, i) => ({
			...{ state: 'ok' as const, exitCode: 0 },
			...{ startedAt: at((i + 1) * HOUR + 4 * MIN), endedAt: at((i + 1) * HOUR - (5 + ((i * 3) % 7)) * MIN) }
		})).map((run, i) => (i === 11 ? { ...run, state: 'unfinished' as const, exitCode: null, endedAt: null } : run))
	]);

	// The connection to juno was down when this was due, so nobody can tell whether it ran.
	const archive = nights(3, 0, 21);
	const missed = archive[0]!;
	const mail = monitor(
		'mail-archive',
		'heartbeat',
		'Mail archive',
		{ componentId: 'cmp_juno', impact: 'degraded' },
		{ schedule: '0 3 * * *', timezone: 'Europe/London', heartbeatGraceSeconds: 3600 },
		{
			...{ lastRunAt: iso(archive[1]! + 6 * MIN), lastOkAt: iso(archive[1]! + 6 * MIN), tokenHint: '…h5Kd' },
			...{ cutOffAt: iso(missed + HOUR), nextRunAt: iso(missed + DAY + HOUR) },
			lastError: `The connection to juno was down when this was due. Waiting until ${iso(missed + DAY + HOUR)
				.slice(0, 16)
				.replace('T', ' ')} GMT`
		}
	);
	runs(
		mail,
		archive.slice(1).map((night, i) => ({
			...{ state: 'ok' as const, exitCode: 0, startedAt: iso(night), endedAt: iso(night + (5 + (i % 3)) * MIN + 11 * SEC) }
		}))
	);

	const offsite = monitor(
		'offsite',
		'heartbeat',
		'Copy of the backups at Grandad’s',
		{ componentId: 'cmp_backups', impact: 'degraded' },
		{ heartbeatGraceSeconds: 86_400 },
		{ intervalSeconds: 7 * 86_400, lastRunAt: at(3 * DAY), lastOkAt: at(3 * DAY), nextRunAt: soon(5 * DAY) }
	);
	runs(
		offsite,
		Array.from({ length: 14 }, (_, i) => ({ state: 'ok' as const, endedAt: at((3 + i * 7) * DAY) }))
	);

	// What Firstline looks at -------------------------------------------------------

	const page = monitor(
		'page',
		'http',
		'Status page from outside',
		{ componentId: 'cmp_internet', managed: true },
		{ url: 'https://status.harbourlane.example/', expectStatus: ['200-299'] },
		{ lastLatencyMs: 84, managed: true }
	);
	certificate(page, 61);
	certificate(
		monitor(
			'films',
			'http',
			'Films',
			{ componentId: 'cmp_films' },
			{ url: 'https://films.harbourlane.example/' },
			{ lastLatencyMs: 47 }
		),
		34
	);
	monitor('mail-port', 'tcp', 'Mail server', { componentId: 'cmp_mail' }, { address: 'mail.harbourlane.example:993' });
	monitor('atlas', 'ping', 'Ping to atlas', { componentId: 'cmp_atlas' }, { hostname: '10.20.0.14' }, { lastLatencyMs: 1 });
	monitor('juno', 'ping', 'Ping to juno', { componentId: 'cmp_juno' }, { hostname: '10.20.0.15' }, { lastLatencyMs: 1 });
	monitor(
		'printer',
		'ping',
		'Printer',
		{
			...{ componentId: 'cmp_printer', impact: 'degraded', state: 'firing', summary: 'no answer to a ping within 10s' },
			...{ stateSince: at(39 * MIN), badSince: at(40 * MIN), suppressedBy: 'mnt_printer' }
		},
		{ hostname: '10.20.0.40' },
		{ lastOkAt: at(41 * MIN), lastError: 'no answer to a ping within 10s', failures: 40, lastLatencyMs: null }
	);
	monitor(
		'recorder',
		'http',
		'Camera recorder',
		{ id: 'chk_own-recorder', componentId: 'cmp_cameras', state: 'unknown', stateSince: at(2 * DAY + 3 * HOUR) },
		{ url: 'http://10.20.3.10:5000/' },
		{
			...{ runnerId: 'run_vega', lastRunAt: at(2 * DAY + 3 * HOUR), lastOkAt: at(2 * DAY + 3 * HOUR), lastLatencyMs: 12 },
			uncheckedSince: at(2 * DAY + 3 * HOUR),
			lastError: "vega isn't connected, so nothing checks this"
		}
	);
	check('builtin', 'Connection to vega', {
		...{
			externalKey: 'run_vega:connection',
			configured: true,
			reportedImpact: 'degraded',
			labels: { runner: 'vega' },
			muted: true
		},
		...{ state: 'firing', stateSince: at(2 * DAY + 3 * HOUR), badSince: at(2 * DAY + 3 * HOUR) },
		summary: `vega hasn't been connected since ${at(2 * DAY + 3 * HOUR)
			.slice(0, 16)
			.replace('T', ' ')} UTC`
	});
	monitor(
		'door',
		'http',
		'Door entry hub',
		{ componentId: 'cmp_door-entry' },
		{ url: 'https://10.20.4.2/', skipTlsVerify: true },
		{ runnerId: 'run_juno', lastLatencyMs: 9 }
	);
	const added = at(2 * HOUR + 5 * MIN);
	const refused = "juno didn't check this: 10.20.4.7:80 isn't on the network list in its configuration";
	monitor(
		'water',
		'http',
		'Water meter',
		{ componentId: 'cmp_home-automation', impact: 'degraded', state: 'unknown', stateSince: added, summary: refused },
		{ url: 'http://10.20.4.7/' },
		{
			...{ runnerId: 'run_juno', createdAt: added, updatedAt: added, uncheckedSince: added, lastError: refused },
			...{ lastRunAt: null, lastOkAt: null, lastLatencyMs: null }
		}
	);
	// Somebody gave it a day before it counts, so there's no incident yet.
	check('builtin', "Monitors that can't be checked", {
		...{ externalKey: 'monitors:unchecked', configured: true, reportedImpact: 'degraded', graceSeconds: 86_400 },
		...{ state: 'firing', stateSince: at(2 * HOUR), badSince: at(2 * HOUR), createdAt: at(90 * DAY) },
		summary: `Water meter: ${refused}`
	});
	monitor(
		'wiki',
		'http',
		'Wiki',
		{ state: 'unknown', summary: 'Turned off' },
		{ url: 'https://wiki.harbourlane.example/' },
		{ enabled: false, lastRunAt: at(38 * DAY), lastOkAt: at(40 * DAY), lastError: 'no such host', lastLatencyMs: null }
	);

	// What the apps say about themselves ----------------------------------------

	/** One problem an app reported, and the check it counts as once it does. */
	const problem = (
		of: Monitor,
		key: string,
		text: string,
		seen: { first: number; last: number; over?: number },
		extra: { link?: string; check?: Partial<Check> | null } = {}
	) => {
		let checkId: string | null = null;
		if (extra.check !== null) {
			// As the server names it since the en dash: the monitor's name and the text, joined with one.
			checkId = check('builtin', `${of.name} – ${text}`, {
				id: `chk_${of.id.slice(4)}-${key}`,
				externalKey: problemKeyPrefix(of.id) + key,
				configured: true,
				reportedImpact: 'degraded',
				labels: { monitor: of.name },
				summary: text,
				state: 'firing',
				stateSince: at(seen.first),
				lastSeenAt: at(seen.last),
				createdAt: at(seen.first),
				...extra.check
			}).id;
		}
		(db.appProblems[of.id] ??= []).push({
			key,
			checkId,
			text,
			link: extra.link ?? '',
			firstSeenAt: at(seen.first),
			lastSeenAt: at(seen.last),
			overSince: seen.over === undefined ? null : at(seen.over)
		});
	};

	const library = monitor(
		'photos-library',
		'app',
		'Photos library',
		{ componentId: 'cmp_photos', impact: 'degraded' },
		{
			request: 'photos-status',
			read: { list: 'issues', text: ['message'], only: { severity: ['warning', 'error'] }, id: ['id'], link: 'wiki' },
			help: 'Free space on atlas, or move the originals to the pool.\n\nThe [storage page](https://photos.harbourlane.example/admin/storage) shows what is left.'
		},
		{
			intervalSeconds: 600,
			timeoutSeconds: 30,
			lastRunAt: at(4 * MIN),
			lastOkAt: at(4 * MIN),
			nextRunAt: soon(6 * MIN),
			lastLatencyMs: 84
		}
	);
	// Under an hour, a problem counts once two answers in a row have it.
	problem(
		library,
		'9f2c4a71e0b3d585',
		'Storage for originals is almost full',
		{ first: 26 * HOUR, last: 4 * MIN },
		{ link: 'https://photos.harbourlane.example/admin/storage', check: { stateSince: at(26 * HOUR) } }
	);
	problem(
		library,
		'b7e19c04d2a8f653',
		"The map tiles can't be reached",
		{ first: 3 * DAY, last: 4 * MIN },
		{ check: { muted: true, stateSince: at(3 * DAY) } }
	);
	problem(library, 'e4a8d1f62b9c3057', 'One import is waiting for a worker', { first: 4 * MIN, last: 4 * MIN }, { check: null });
	problem(
		library,
		'f6a2b8c4d0e19753',
		'A duplicate was found in the library',
		{ first: 6 * HOUR, last: 5 * HOUR, over: 5 * HOUR },
		{ check: null }
	);
	problem(
		library,
		'c3d5e7f901a2b486',
		'The faces database was rebuilding',
		{ first: 3 * DAY, last: 2 * DAY, over: 2 * DAY },
		{ check: { state: 'ok', summary: 'OK', stateSince: at(2 * DAY) } }
	);

	monitor(
		'mail-sign-ins',
		'app',
		'Mail sign-ins',
		{ componentId: 'cmp_mail', impact: 'degraded' },
		{
			request: 'mail-sign-ins',
			read: { list: 'results', text: ['error'], only: { ok: ['false'] }, id: ['id'] },
			help: "Sign in at the provider, make a new session and paste it into the app's settings."
		},
		{
			intervalSeconds: 86_400,
			timeoutSeconds: 300,
			lastRunAt: at(2 * HOUR),
			lastOkAt: at(2 * HOUR),
			nextRunAt: soon(22 * HOUR),
			lastLatencyMs: 1450
		}
	);

	// Brought in yesterday and not used yet -----------------------------------------

	const compared = (kind: string, checkId: string, placed: Partial<Check>): Partial<Check> => {
		const old = db.checks.find((c) => c.id === checkId)!;
		return {
			componentId: old.componentId,
			impact: old.impact,
			muted: true,
			createdAt: at(DAY),
			...placed,
			id: `chk_own-${kind}-${old.externalKey}`
		};
	};
	const comparing = (it: Monitor, kind: string, checkId?: string) => {
		db.comparedWith[it.id] = { kind, checkId };
		it.comparing = true;
	};
	const yesterday = { createdAt: at(DAY), updatedAt: at(DAY) };
	for (const [app, latency] of [
		['Recipes', 38],
		['Music', 26]
	] as const) {
		const checkId = `chk_${app.toLowerCase()}-website`;
		const url = `https://${app.toLowerCase()}.harbourlane.example/`;
		const placed = compared('kuma', checkId, { stateSince: at(DAY) });
		comparing(
			monitor(`own-${app.toLowerCase()}`, 'http', `${app} website`, placed, { url }, { ...yesterday, lastLatencyMs: latency }),
			'kuma',
			checkId
		);
	}
	comparing(
		monitor(
			'own-dns',
			'dns',
			'DNS resolver',
			compared('kuma', 'chk_dns-resolver', {
				state: 'firing',
				stateSince: at(26 * MIN),
				summary: 'no answer from 10.20.0.53 within 10s'
			}),
			{ hostname: 'harbourlane.example', recordType: 'A', resolver: '10.20.0.53' },
			{
				...yesterday,
				lastError: 'no answer from 10.20.0.53 within 10s',
				failures: 26,
				lastOkAt: at(28 * MIN),
				lastLatencyMs: null
			}
		),
		'kuma',
		'chk_dns-resolver'
	);
	// Uptime Kuma has said nothing about this one, so there's no old check either.
	const broken = 'unexpected HTTP status 502';
	comparing(
		monitor(
			'own-feeds',
			'http',
			'Feeds website',
			{ muted: true, createdAt: at(DAY), state: 'firing', stateSince: at(3 * HOUR), summary: broken },
			{ url: 'https://feeds.harbourlane.example/' },
			{ ...yesterday, lastError: broken, failures: 184, lastOkAt: at(3 * HOUR + MIN), lastLatencyMs: 22 }
		),
		'kuma'
	);
	comparing(
		monitor(
			'own-renewal',
			'heartbeat',
			'Certificate renewal',
			compared('healthchecks', 'chk_certificate-renewal', { state: 'unknown', stateSince: at(DAY), summary: '' }),
			{ schedule: '0 5 * * 1', timezone: 'UTC', heartbeatGraceSeconds: 7200 },
			{ ...yesterday, lastRunAt: null, lastOkAt: null, nextRunAt: soon(6 * DAY), tokenHint: '…c4e1' }
		),
		'healthchecks',
		'chk_certificate-renewal'
	);
}

/** Probes go on while the demo runs, so a monitor that's fine has always been looked at within its interval. */
export function lookedAt(m: Monitor, now: number): Monitor {
	const interval = m.intervalSeconds * SEC;
	const often = m.kind !== 'heartbeat' || (interval > 0 && interval <= 5 * MIN);
	if (!often || !m.enabled || !m.lastRunAt || m.lastError || Date.parse(m.nextRunAt) > now) return m;
	const last = now - ((now - Date.parse(m.lastRunAt)) % interval);
	const wobble = m.lastLatencyMs === null ? null : Math.max(1, Math.round(m.lastLatencyMs * (0.85 + ((last / SEC) % 30) / 100)));
	const [lastRunAt, nextRunAt] = [new Date(last).toISOString(), new Date(last + interval).toISOString()];
	return { ...m, lastRunAt, lastOkAt: lastRunAt, nextRunAt, lastLatencyMs: wobble };
}

/** A number between 0 and 1 that's always the same for the same text. */
function chance(text: string): number {
	let hash = 2166136261;
	for (let i = 0; i < text.length; i++) hash = Math.imul(hash ^ text.charCodeAt(i), 16777619);
	hash ^= hash >>> 15;
	return ((Math.imul(hash, 2246822519) >>> 0) % 10_000) / 10_000;
}

const usual: Partial<Record<Monitor['kind'], number>> = { http: 40, tcp: 12, dns: 9, ping: 2, app: 90 };

/** What the probes of a monitor found. It's made up from its ID, so it's the same each time it's asked for. */
function hoursOf(m: Monitor, days: number, now: number): Api.MonitorHour[] {
	if (m.kind === 'heartbeat' || !m.lastRunAt) return [];
	const to = m.enabled && !m.uncheckedSince ? now : Date.parse(m.lastRunAt);
	const from = Math.max(now - days * DAY, Date.parse(m.createdAt));
	const base = m.lastLatencyMs ?? usual[m.kind]!;
	const failing = m.lastError && m.lastOkAt && to === now ? Date.parse(m.lastOkAt) : Infinity;
	const list: Api.MonitorHour[] = [];
	for (let hour = Math.ceil(from / HOUR) * HOUR; hour <= to; hour += HOUR) {
		const key = `${m.id} ${hour / HOUR}`;
		const runs = Math.max(1, Math.round((Math.min(HOUR, to - hour) / HOUR) * (3600 / m.intervalSeconds)));
		// Busier in the evening, and now and then something else runs at the same time.
		const evening = 1 + 0.35 * Math.max(0, Math.sin(((((hour / HOUR) % 24) - 13) / 11) * Math.PI));
		const busy = chance(`${key} busy`) > 0.985 ? 2.4 : 1;
		const average = base * evening * busy * (0.9 + chance(key) * 0.2);
		const trouble = chance(`${key} failed`) > 0.9965 ? Math.ceil(runs * chance(`${key} how many`)) : 0;
		const failures =
			hour + HOUR > failing
				? Math.min(runs, Math.ceil(((Math.min(now, hour + HOUR) - Math.max(failing, hour)) / HOUR) * runs))
				: trouble;
		const worked = failures < runs;
		list.push({
			...{ hour: new Date(hour).toISOString(), runs, failures },
			lowMs: worked ? Math.max(1, Math.round(average * 0.72)) : null,
			averageMs: worked ? Math.round(average) : null,
			highMs: worked ? Math.round(average * (1.5 + chance(`${key} high`) * 1.6) + 1) : null
		});
	}
	return list;
}

export function historyOf(db: Db, m: Monitor, days: number, now: number): Api.MonitorHistory {
	const share = (days: number) => {
		const hours = hoursOf(m, days, now);
		const runs = hours.reduce((sum, h) => sum + h.runs, 0);
		const failures = hours.reduce((sum, h) => sum + h.failures, 0);
		return runs ? 100 * (1 - failures / runs) : null;
	};
	const jobs = db.monitorRuns[m.id] ?? [];
	const bad = jobs.filter((run) => run.state === 'failed' || run.state === 'unfinished');
	const reported = (days: number) => {
		if (!m.lastRunAt) return null;
		const down = bad.filter((run) => now - Date.parse(run.startedAt!) < days * DAY).length;
		return (
			100 * (1 - (down * DAY * (m.intervalSeconds ? 1 / 24 : 1)) / (Math.min(days, (now - Date.parse(m.createdAt)) / DAY) * DAY))
		);
	};
	const of = m.kind === 'heartbeat' ? reported : share;
	const component = db.checks.find((c) => c.id === m.checkId)?.componentId;
	const since = m.lastRunAt ? new Date(Math.max(Date.parse(m.createdAt), now - 365 * DAY)).toISOString() : null;
	return {
		uptime: { day: of(1), month: of(30), year: of(365), since },
		hours: hoursOf(m, days, now),
		runs: jobs.slice(0, 50),
		incidents:
			m.kind === 'heartbeat' || m.comparing
				? []
				: db.incidents
						.filter((i) => i.status === 'resolved' && i.components.some((c) => c.componentId === component))
						.slice(0, 10)
	};
}

/** The same as the server writes, for what the demo has. */
export function configText(db: Db, ids?: readonly string[]): string {
	const list = db.monitors.filter((m) => !ids?.length || ids.includes(m.id));
	const missing = new Set<string>();
	const scalar = (value: unknown) =>
		typeof value === 'string' && !/^([a-z][\w/.-]*|https?:\/\/[\w/.-]+)( [\w/.-]+)*$/i.test(value)
			? JSON.stringify(value)
			: String(value);
	const written = (name: string, value: unknown, indent: string): string[] =>
		Array.isArray(value)
			? [`${indent}${name}:`, ...value.map((v) => `${indent}  - ${scalar(v)}`)]
			: value && typeof value === 'object'
				? [`${indent}${name}:`, ...Object.entries(value).flatMap(([n, v]) => written(n, v, `${indent}  `))]
				: [`${indent}${name}: ${scalar(value)}`];
	const text = list.flatMap((m) => {
		const check = db.checks.find((c) => c.id === m.checkId)!;
		const component = db.components.find((c) => c.id === check.componentId);
		if (component && !component.managed) missing.add(component.slug);
		const variable = m.name
			.normalize('NFKD')
			.replaceAll(/[^A-Za-z0-9]+/g, '_')
			.toUpperCase();
		const lines: [string, unknown, string?][] = [
			['component', component?.slug],
			['runner', db.runners.find((r) => r.id === m.runnerId)?.name],
			['enabled', m.enabled ? undefined : false],
			[
				'muted',
				check.muted || undefined,
				m.comparing ? "It's still compared with the tool it came from. Take this out when it should count." : undefined
			],
			['impact', check.impact ?? undefined],
			['intervalSeconds', m.intervalSeconds || undefined],
			['slug', m.slug || undefined],
			[
				'token',
				m.kind === 'heartbeat' && !m.slug ? `\${PING_${variable}}` : undefined,
				"The end of its address. Firstline can't show that again, so set it in the environment."
			],
			['config', m.config]
		];
		return [
			`  - name: ${scalar(m.name)}`,
			`    kind: ${m.kind}`,
			...lines
				.filter(([, value]) => value !== undefined)
				.flatMap(([name, value, note]) => [...(note ? [`    # ${note}`] : []), ...written(name, value, '    ')])
		];
	});
	const first = missing.size
		? [`# These components aren't in your config files yet, and have to be: ${[...missing].toSorted().join(', ')}`]
		: [];
	return [...first, 'monitors:', ...text, ''].join('\n');
}

// What the other tools have --------------------------------------------------------

interface Theirs {
	name: string;
	// No other tool has an app report, so one never comes in from them.
	kind: Exclude<Monitor['kind'], 'app'>;
	config: Monitor['config'];
	intervalSeconds?: number;
	slug?: string;
	enabled?: boolean;
	changed?: string[];
	refused?: string;
	/** The slug of the component that it's about. */
	about?: string;
}

const apps = [
	'Photos',
	'Mail',
	'Files',
	'Notes',
	'Calendar',
	'Recipes',
	'Films',
	'Music',
	'Audiobooks',
	'Requests',
	'Home automation'
];
const more = [
	'Bookmarks',
	'Paperwork',
	'Budget',
	'Feeds',
	'Passwords',
	'Maps',
	'Weather',
	'Radio',
	'Podcasts',
	'Printing',
	'Downloads',
	'Chess',
	'Plants',
	'Genealogy'
];

function inKuma(): Theirs[] {
	const slug = (name: string) => name.toLowerCase().replaceAll(' ', '-');
	const web = (name: string, about?: string): Theirs => ({
		...{ name: `${name} website`, kind: 'http', config: { url: `https://${slug(name)}.harbourlane.example/` } },
		...(about && { about })
	});
	const port = (name: string, address: string, about?: string): Theirs => ({
		name,
		kind: 'tcp',
		config: { address },
		...(about && { about })
	});
	return [
		...apps.map((name) => web(name, slug(name))),
		...more.map((name) => web(name)),
		...apps.map((name, i): Theirs => ({
			...{ name: `${name} answers inside`, kind: 'http', config: { url: `http://10.20.0.14:${8100 + i}/`, expectBody: name } },
			about: slug(name)
		})),
		...['photos-db', 'mail-db', 'files-db', 'notes-db', 'calendar-db', 'recipes-db'].map((name, i) =>
			port(`${name} port`, `10.20.0.1${i % 2 ? 5 : 4}:5432`, name.replace('-db', ''))
		),
		port('Mail SMTP', 'mail.harbourlane.example:25', 'mail'),
		port('Mail submission', 'mail.harbourlane.example:465', 'mail'),
		port('Mail IMAP', 'mail.harbourlane.example:993', 'mail'),
		port('SSH on atlas', '10.20.0.14:22', 'atlas'),
		port('SSH on juno', '10.20.0.15:22', 'juno'),
		port('File shares', '10.20.0.14:445', 'files'),
		...[
			'Router',
			'Switch upstairs',
			'Switch downstairs',
			'Access point kitchen',
			'Access point attic',
			'Access point garden',
			'Printer ping',
			'Doorbell',
			'Television',
			'Heat pump',
			'Solar inverter',
			'Backup power'
		].map((name, i): Theirs => ({ name, kind: 'ping', config: { hostname: `10.20.0.${30 + i}` } })),
		...['harbourlane.example', 'mail.harbourlane.example', 'photos.harbourlane.example'].map((hostname): Theirs => ({
			name: `DNS of ${hostname}`,
			kind: 'dns',
			config: { hostname, recordType: 'A', resolver: '10.20.0.53' },
			intervalSeconds: 300,
			about: 'dns'
		})),
		{
			name: 'DNS resolver',
			kind: 'dns',
			config: { hostname: 'harbourlane.example', recordType: 'A', resolver: '10.20.0.53' },
			about: 'dns'
		},
		{
			name: 'Camera recorder page',
			kind: 'http',
			config: { url: 'https://10.20.3.10:5001/', skipTlsVerify: true },
			about: 'cameras'
		},
		...['Front', 'Back', 'Garage', 'Drive'].map((name, i): Theirs =>
			port(`Camera ${name.toLowerCase()}`, `10.20.3.${20 + i}:554`, 'cameras')
		),
		{
			...{ name: 'Metrics', kind: 'http', config: { url: 'https://metrics.harbourlane.example/healthz' } },
			changed: [
				'It signs in there, and the login stays behind. Until you add it as a header with a stored secret, this checks the address without one.'
			]
		},
		{
			...{
				name: 'Media API',
				kind: 'http',
				config: { url: 'https://films.harbourlane.example/api/health', headers: { Accept: 'application/json' } },
				about: 'films'
			},
			changed: [
				'Some headers stay behind, because they can hold a password or a key: X-Api-Key. Add them by hand, with a stored secret.'
			]
		},
		{
			name: 'Old shop',
			kind: 'http',
			config: { url: 'https://shop.harbourlane.example/' },
			enabled: false,
			changed: ["It's paused there, so it comes in switched off."]
		},
		...['Nightly media scan', 'Photo thumbnails', 'Router config copy'].map((name): Theirs => ({
			...{ name, kind: 'heartbeat', config: { heartbeatGraceSeconds: 3600 }, intervalSeconds: 86_400 },
			changed: ["Its job has to report to a new address, which you see once it's in."]
		})),
		{
			name: 'Infrastructure',
			kind: 'http',
			config: {},
			refused: "It's a group, and Firstline has none. The monitors in it come in by themselves."
		},
		{
			name: 'photos-api container',
			kind: 'http',
			config: {},
			refused: 'Firstline has nothing that checks this. Its type is "docker" in Uptime Kuma.'
		},
		{
			name: 'Lights broker',
			kind: 'http',
			config: {},
			refused: 'Firstline has nothing that checks this. Its type is "mqtt" in Uptime Kuma.'
		},
		{
			name: 'Block world server',
			kind: 'http',
			config: {},
			refused: 'Firstline has nothing that checks this. Its type is "gamedig" in Uptime Kuma.'
		},
		{
			name: 'Guest wifi is off',
			kind: 'http',
			config: {},
			refused: "It's upside down: it's fine when the address doesn't answer. Firstline has nothing like that."
		}
	];
}

function inHealthchecks(): Theirs[] {
	const job = (name: string, schedule: string, minutes: number, about?: string, more: Partial<Theirs> = {}): Theirs => ({
		...{ name, kind: 'heartbeat', slug: name.toLowerCase().replaceAll(' ', '-'), intervalSeconds: 0 },
		...{ config: { schedule, timezone: 'Europe/London', heartbeatGraceSeconds: minutes * 60 }, ...(about && { about }), ...more }
	});
	return [
		job('Nightly backup of atlas', '0 3 * * *', 90, 'backups'),
		job('Nightly backup of juno', '30 3 * * *', 60, 'backups'),
		job('Certificate renewal', '0 5 * * 1', 120, 'internet'),
		...apps.map((name, i) => job(`Backup of ${name.toLowerCase()}`, `${i * 5} 1 * * *`, 45, 'backups')),
		...apps.slice(0, 8).map((name, i) => job(`Dump of the ${name.toLowerCase()} database`, `${i * 7} 0 * * *`, 30, 'backups')),
		...['atlas', 'juno', 'vega'].flatMap((host) => [
			job(`Updates on ${host}`, '0 6 * * 6', 180, host),
			job(`Clean up containers on ${host}`, '30 4 * * 0', 60, host),
			job(`SMART test on ${host}`, '0 2 * * 3', 720, host)
		]),
		job('Scrub of the pool', '0 4 1 * *', 1440, 'atlas'),
		job('Snapshots of the pool', '*/15 * * * *', 10, 'atlas'),
		job('Sync to the garage', '0 */6 * * *', 60, 'backups', {
			changed: ['There, words in what the job sends say how it went. Here, only the address and the exit code do.']
		}),
		job('Restore test', '0 9 1 */3 *', 1440, 'backups', {
			enabled: false,
			changed: ["It's paused there, so it comes in switched off."]
		}),
		job('Holiday lights', '@daily', 60, 'home-automation'),
		...['Weather data', 'Energy report', 'Calendar feeds', 'Dynamic DNS', 'Speed test', 'Block lists', 'Media scan'].map(
			(name, i) => ({
				...{
					name,
					kind: 'heartbeat' as const,
					config: { heartbeatGraceSeconds: 1800 },
					intervalSeconds: [3600, 86_400, 900, 300, 21_600, 86_400, 86_400][i]!
				},
				slug: name.toLowerCase().replaceAll(' ', '-')
			})
		),
		{
			...{ name: 'Quarterly key check', kind: 'heartbeat', config: {} },
			refused: "It waits longer than 31 days for a report, and Firstline doesn't. Give it a cron schedule in Healthchecks first."
		},
		{
			...{ name: 'Log rotation', kind: 'heartbeat', config: {} },
			refused:
				"Its schedule isn't a cron schedule, but one for systemd (OnCalendar). Give it a cron schedule in Healthchecks first."
		}
	];
}

/** What another tool has, fitted between what's here, by the rules of the real one. */
export function proposalsFrom(db: Db, kind: string): Api.Proposal[] {
	const names = new Map(db.monitors.map((m) => [m.name, m]));
	const slugs = new Set(db.monitors.map((m) => m.slug));
	return (kind === 'kuma' ? inKuma() : inHealthchecks()).map((theirs, i): Api.Proposal => {
		const said = { theirName: theirs.name, changed: [...(theirs.changed ?? [])], check: {}, muted: false };
		if (theirs.refused) return { ...said, changed: [], refused: theirs.refused };
		const taken = names.get(theirs.name);
		const wanted = { kind: theirs.kind, config: theirs.config, intervalSeconds: theirs.intervalSeconds ?? 60 };
		if (taken && (taken.kind === 'heartbeat' || target(taken) === target(wanted)))
			return { ...said, changed: [], refused: `It's here already, as ${taken.name}.` };
		const name = taken ? `${theirs.name} 2` : theirs.name;
		if (taken) said.changed.unshift(`There's already a monitor with its name, so it's called ${name}.`);
		const slug = theirs.slug && !slugs.has(theirs.slug) ? theirs.slug : '';
		const old = db.checks.find((c) => c.sourceId === `src_${kind}` && c.name === theirs.name);
		const componentId = old ? old.componentId : theirs.about && `cmp_${theirs.about}`;
		return {
			...said,
			muted: old?.muted ?? false,
			...(old && { oldCheckId: old.id }),
			check: { ...(componentId && { componentId }), ...(old?.impact && { impact: old.impact }) },
			monitor: {
				...{ key: old?.externalKey ?? String(500 + i), theirName: theirs.name, name, slug, ...wanted },
				...{ enabled: theirs.enabled ?? true, timeoutSeconds: 10, failuresToFire: theirs.kind === 'heartbeat' ? 1 : 2 },
				...(kind === 'healthchecks' && { address: `7f3a1c20-5b1e-4c7d-9a42-${String(i).padStart(12, '0')}` })
			}
		};
	});
}

// What asking a request gives -----------------------------------------------------------

/**
 * What asking a request gives in the demo, by request name: a finished answer, whatever `read` says.
 * The demo doesn't read answers itself; internal/appreport is the only reader, on the server.
 */
export const triedAnswers: Record<string, Api.TryMonitorAnswer> = {
	'heating-status': { latencyMs: 42, report: { entries: 2, leftOut: 0, unread: 0, problems: [{ text: 'Low pressure' }] } },
	'library-queues': { latencyMs: 42, report: { entries: 5, leftOut: 0, unread: 0, problems: [{ text: 'Thumbnails' }] } },
	'photos-status': {
		latencyMs: 42,
		report: {
			entries: 4,
			leftOut: 0,
			unread: 0,
			problems: [
				{ text: 'Storage for originals is almost full', link: 'https://photos.harbourlane.example/admin/storage' },
				{ text: "The map tiles can't be reached" },
				{ text: 'One import is waiting for a worker' }
			]
		}
	},
	'mail-sign-ins': { latencyMs: 42, report: { entries: 4, leftOut: 0, unread: 0, problems: [] } }
};
