import { outcomeOf } from '../lib/config/rules.ts';
import type { Check, Db, Monitor } from './db.ts';

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

/**
 * More of what the configuration pages show: monitors of every kind, checks nobody has placed yet, work
 * planned ahead, and a few things that come from config files. Nothing here changes a component's status.
 */
export function addConfig(db: Db, now: number) {
	const at = (msAgo: number) => new Date(now - msAgo).toISOString();
	const soon = (ms: number) => at(-ms);
	const old = at(200 * DAY);

	const check = (sourceId: string, name: string, extra: Partial<Check> = {}): Check => {
		const made: Check = {
			id: `chk_${name.toLowerCase().replaceAll(/[^a-z0-9]+/g, '-')}`,
			sourceId: `src_${sourceId}`,
			externalKey: String(300 + db.checks.length),
			name,
			componentId: null,
			impact: null,
			reportedImpact: 'outage',
			configured: false,
			graceSeconds: null,
			muted: false,
			state: 'ok',
			stateSince: at(9 * DAY),
			badSince: null,
			summary: 'OK',
			labels: {},
			url: '',
			incidentId: null,
			lastIncidentId: null,
			suppressedBy: null,
			suppressedUntil: null,
			managed: false,
			lastSeenAt: at(40_000),
			createdAt: at(120 * DAY),
			...extra
		};
		db.checks.push(made);
		db.alerts.push({
			id: `alr_config_${db.alerts.length}`,
			sourceId: made.sourceId,
			checkId: made.id,
			state: made.state,
			title: made.name,
			summary: made.summary,
			payload: JSON.stringify({ name: made.name, status: made.state }, null, 2),
			occurredAt: made.stateSince,
			receivedAt: made.stateSince
		});
		return made;
	};

	check('kuma', 'Photos upload', { labels: { group: 'Home' }, createdAt: at(3 * HOUR), summary: '200 OK' });
	check('netdata', 'juno disk space', {
		labels: { host: 'juno', chart: 'disk_space./', alarm: 'disk_space_usage' },
		reportedImpact: 'degraded',
		createdAt: at(4 * DAY)
	});
	check('netdata', 'juno memory', {
		labels: { host: 'juno', chart: 'system.ram', alarm: 'ram_in_use' },
		reportedImpact: 'degraded',
		createdAt: at(4 * DAY)
	});

	const monitor = (id: string, kind: Monitor['kind'], name: string, placed: Partial<Check>, values: Partial<Monitor>) => {
		const { id: checkId } = check('builtin', name, { configured: true, externalKey: `mon_${id}`, ...placed });
		db.monitors.push({
			id: `mon_${id}`,
			kind,
			name,
			checkId,
			config: {},
			slug: '',
			runnerId: null,
			intervalSeconds: 60,
			timeoutSeconds: 10,
			failuresToFire: kind === 'heartbeat' ? 1 : 2,
			failures: 0,
			enabled: true,
			managed: false,
			comparing: false,
			tokenHint: kind === 'heartbeat' ? 'm2Wd' : '',
			lastRunAt: at(25_000),
			lastOkAt: at(25_000),
			lastError: '',
			lastLatencyMs: kind === 'heartbeat' ? null : 31,
			nextRunAt: soon(35_000),
			cutOffAt: null,
			createdAt: old,
			updatedAt: at(30 * DAY),
			...values
		});
	};
	monitor(
		'offsite',
		'heartbeat',
		'Copy of the backups at Grandad’s',
		{ componentId: 'cmp_backups', impact: 'degraded' },
		{
			intervalSeconds: 7 * 86_400,
			config: { heartbeatGraceSeconds: 86_400 },
			lastRunAt: at(3 * DAY),
			lastOkAt: at(3 * DAY),
			nextRunAt: soon(5 * DAY)
		}
	);
	monitor(
		'page',
		'http',
		'Status page from outside',
		{ componentId: 'cmp_internet' },
		{
			config: { url: 'https://status.harbourlane.example/', method: 'GET', expectStatus: ['200-299'], certDaysLeft: 14 },
			lastLatencyMs: 84,
			managed: true
		}
	);
	monitor(
		'wiki',
		'http',
		'Wiki',
		{ state: 'unknown', summary: 'Turned off' },
		{
			config: { url: 'https://wiki.harbourlane.example/', method: 'GET' },
			enabled: false,
			lastRunAt: at(38 * DAY),
			lastOkAt: at(40 * DAY),
			lastError: 'no such host',
			lastLatencyMs: null
		}
	);
	const page = db.checks.find((c) => c.externalKey === 'mon_page')!;
	page.managed = true;

	db.maintenance.push(
		{
			id: 'mnt_juno',
			title: 'Moving a server to the new cupboard',
			description: 'Mail that arrives meanwhile is delivered afterwards. The lights keep working from their switches.',
			status: 'scheduled',
			public: true,
			componentIds: ['cmp_juno'],
			startsAt: soon(7 * DAY + 9 * HOUR),
			endsAt: soon(7 * DAY + 12 * HOUR),
			startedAt: null,
			completedAt: null,
			createdBy: 'usr_priya',
			createdAt: at(3 * DAY),
			updatedAt: at(3 * DAY)
		},
		{
			id: 'mnt_scrub',
			title: 'Scrub the pool',
			description: '',
			status: 'completed',
			public: false,
			componentIds: ['cmp_backups'],
			startsAt: at(6 * DAY),
			endsAt: at(6 * DAY - 8 * HOUR),
			startedAt: at(6 * DAY),
			completedAt: at(6 * DAY - 7 * HOUR),
			createdBy: 'usr_tom',
			createdAt: at(8 * DAY),
			updatedAt: at(6 * DAY - 7 * HOUR)
		}
	);

	db.changes.push({
		id: 'chg_5',
		kind: 'deploy',
		title: 'files 31.0.4',
		body: 'Security release. The image is pinned by digest.',
		url: 'https://git.harbourlane.example/home/deploys/416',
		author: 'ci',
		components: ['files'],
		occurredAt: at(5 * HOUR),
		createdAt: at(5 * HOUR)
	});

	const home = db.sources.find((s) => s.id === 'src_homeassistant');
	if (home) home.config = { key: 'device.id', name: 'device.name', state: 'state', firing: ['off', 'unavailable'], ok: ['on'] };

	// Files keep what's in them. Saving rules would otherwise undo every check that was placed by hand.
	for (const c of db.checks) {
		if (c.configured || c.managed) continue;
		const outcome = outcomeOf(db.checkRules, c);
		const placed = c.componentId === outcome.componentId && !c.muted;
		if (placed) Object.assign(c, outcome);
		else c.configured = true;
	}
	const dns = db.components.find((c) => c.slug === 'dns');
	if (dns) dns.managed = true;
}
