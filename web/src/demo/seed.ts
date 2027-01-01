import { sampleMemories } from './memories.ts';
import { approvalAction, argumentLines } from './approval.ts';
import { addConfig } from './configSeed.ts';
import type { Check, Component, Db, Incident, Page, Run, TimelineEntry, ToolCall, Update } from './db.ts';
import { ranOf } from './helpers.ts';
import { heatingBook, installedCode, installedFile } from './plugin-files.ts';
import { seedCode, seedPlugin } from './plugins.ts';
import { asksForTheRest, proposalTool, runbackup, runnerTools, sendsTo, tool } from './tools.ts';

const MIN = 60_000;
const HOUR = 60 * MIN;
const DAY = 24 * HOUR;

/** What the search for a key gives: names and never a value. */
const BACKUP_KEYS = `{
  "store": "keys",
  "keys": [
    {
      "key": "BACKUP_PASSWORD"
    },
    {
      "key": "BACKUP_REPORT_URL"
    }
  ]
}`;

/**
 * A believable week in a small household's homelab. Photos is down right now: its database ran out of
 * space, the responder has worked out why, and it wants to raise a quota. Every ID used anywhere
 * exists, and every status follows from the checks and incidents behind it.
 */
export function seed(now: number): Db {
	const at = (msAgo: number) => new Date(now - msAgo).toISOString();
	const soon = (ms: number) => at(-ms);
	const old = at(200 * DAY);

	// People ------------------------------------------------------------------

	const person = (id: string, name: string, role: 'viewer' | 'responder' | 'admin', extra = {}) => ({
		id,
		name,
		email: `${name.split(' ')[0]!.toLowerCase()}@harbourlane.example`,
		role,
		hasPassword: true,
		ssoLinked: false,
		timezone: 'Europe/London',
		hours: [
			{ days: [1, 2, 3, 4, 5], start: '09:00', end: '22:00' },
			{ days: [0, 6], start: '10:00', end: '23:00' }
		],
		disabled: false,
		roleFromSso: false,
		managed: false,
		managedFields: { name: false, timezone: false, hours: false },
		createdAt: old,
		updatedAt: at(9 * DAY),
		lastLoginAt: at(6 * HOUR),
		...extra
	});
	/** Made for the computer that the demo runs on, unless `extra` has another domain. */
	const passkey = (userId: string, name: string, extra: Partial<Db['passkeys'][number]>): Db['passkeys'][number] => ({
		...{ id: `pky_${userId.slice(4)}_${name.split(' ').at(-1)!.toLowerCase()}`, userId, name, credential: btoa(userId + name) },
		...{ domain: 'localhost', works: true, synced: false, createdAt: old, lastUsedAt: null, phoneUsedAt: null },
		...extra
	});
	const users: Db['users'] = [
		person('usr_priya', 'Priya Raman', 'admin', { ssoLinked: true, lastLoginAt: at(22 * MIN) }),
		person('usr_tom', 'Tom Okafor', 'responder'),
		person('usr_jonah', 'Jonah Reyes', 'responder', {
			hasPassword: false,
			ssoLinked: true,
			roleFromSso: true,
			signsApprovals: true,
			timezone: 'America/New_York',
			lastLoginAt: at(3 * DAY)
		}),
		person('usr_mette', 'Mette Lund', 'viewer', { hours: [], lastLoginAt: at(12 * DAY) }),
		person('usr_sam', 'Sam Whitlock', 'responder', { disabled: true, lastLoginAt: at(96 * DAY) })
	];

	// Components --------------------------------------------------------------

	const groups: Db['groups'] = [
		['apps', 'Apps'],
		['media', 'Media'],
		['home', 'Home'],
		['infrastructure', 'Infrastructure']
	].map(([slug, name], position) => ({
		id: `grp_${slug}`,
		slug: slug!,
		name: name!,
		position,
		collapsed: slug === 'infrastructure',
		managed: false,
		createdAt: old,
		updatedAt: old
	}));

	const components: Component[] = [];
	const component = (group: string, name: string, dependsOn: string[], extra: Partial<Component> = {}) => {
		const slug = name.toLowerCase().replaceAll(' ', '-');
		components.push({
			id: `cmp_${slug}`,
			slug,
			name,
			groupId: `grp_${group}`,
			description: '',
			dependsOn: dependsOn.map((d) => `cmp_${d}`),
			position: components.length,
			public: true,
			critical: false,
			alwaysPage: false,
			escalationPolicyId: null,
			runnerId: null,
			status: 'operational',
			statusSince: at(11 * DAY),
			overrideStatus: null,
			overrideReason: '',
			managed: false,
			createdAt: old,
			updatedAt: at(11 * DAY),
			...extra
		});
	};
	component('apps', 'Photos', ['atlas'], {
		critical: true,
		description: 'Everyone’s photos and videos',
		status: 'outage',
		statusSince: at(13 * MIN),
		runnerId: 'run_atlas'
	});
	component('apps', 'Mail', ['juno', 'dns'], { critical: true, description: 'Sending and receiving mail' });
	component('apps', 'Files', ['atlas'], { description: 'Shared folders and sync' });
	component('apps', 'Notes', ['atlas']);
	component('apps', 'Calendar', ['juno']);
	component('apps', 'Recipes', ['juno']);
	component('media', 'Films', ['atlas']);
	component('media', 'Music', ['atlas']);
	component('media', 'Audiobooks', ['atlas']);
	component('media', 'Requests', ['juno']);
	component('home', 'Home automation', ['juno'], {
		alwaysPage: true,
		escalationPolicyId: 'esc_alarms',
		description: 'Lights, heating and alarms'
	});
	component('home', 'Cameras', ['vega']);
	component('home', 'Door entry', ['home-automation'], { escalationPolicyId: 'esc_alarms' });
	component('home', 'Printer', [], { status: 'maintenance', statusSince: at(40 * MIN) });
	component('infrastructure', 'atlas', [], { public: false, runnerId: 'run_atlas', description: 'Storage and most containers' });
	component('infrastructure', 'juno', [], {
		public: false,
		runnerId: 'run_juno',
		description: 'Mail, calendar and home automation'
	});
	component('infrastructure', 'vega', [], { public: false, runnerId: 'run_vega', description: 'Cameras, in the garage' });
	component('infrastructure', 'DNS', [], { critical: true, public: false });
	component('infrastructure', 'Internet', [], { critical: true });
	component('infrastructure', 'Backups', ['atlas'], { public: false, status: 'degraded', statusSince: at(5 * HOUR) });

	// Sources and checks ------------------------------------------------------

	const source = (id: string, kind: Db['sources'][number]['kind'], name: string, seen: number | null, extra = {}) => ({
		id: `src_${id}`,
		kind,
		name,
		tokenHint: kind === 'builtin' ? '' : id.slice(0, 2) + '7Q',
		config: {},
		enabled: true,
		managed: false,
		lastSeenAt: seen === null ? null : at(seen),
		createdAt: old,
		updatedAt: at(30 * DAY),
		...extra
	});
	const sources: Db['sources'] = [
		source('builtin', 'builtin', 'Firstline', 20_000),
		source('kuma', 'kuma', 'Kuma', 35_000),
		source('healthchecks', 'healthchecks', 'Healthchecks', 4 * MIN),
		source('netdata', 'netdata', 'Netdata on atlas', 2 * HOUR, {
			lastError:
				'This source has reached its limit of 5,000 checks. Alerts for new checks are being dropped. Remove unused checks to make room.'
		}),
		source('alerts', 'alertmanager', 'Alertmanager', 11 * MIN),
		source('homeassistant', 'webhook', 'Home Assistant', 26 * HOUR, {
			config: { name: '$.device', state: '$.state', firing: ['off', 'unavailable'] }
		}),
		source('grafana', 'grafana', 'Old Grafana', 61 * DAY, { enabled: false })
	];

	const checks: Check[] = [];
	const check = (src: string, name: string, componentId: string | null, extra: Partial<Check> = {}) => {
		const id = `chk_${name.toLowerCase().replaceAll(/[^a-z0-9]+/g, '-')}`;
		checks.push({
			id,
			sourceId: `src_${src}`,
			externalKey: String(100 + checks.length),
			name,
			componentId: componentId && `cmp_${componentId}`,
			impact: null,
			reportedImpact: 'outage',
			configured: false,
			graceSeconds: null,
			muted: false,
			state: 'ok',
			stateSince: at(11 * DAY),
			badSince: null,
			summary: 'OK',
			labels: src === 'kuma' ? { group: 'Home' } : {},
			url: src === 'kuma' ? `https://kuma.harbourlane.example/dashboard/${100 + checks.length}` : '',
			incidentId: null,
			lastIncidentId: null,
			suppressedBy: null,
			suppressedUntil: null,
			managed: false,
			lastSeenAt: at(35_000),
			createdAt: at(180 * DAY),
			...extra
		});
		return id;
	};
	const firing = (msAgo: number, incidentId: string | null, summary: string): Partial<Check> => ({
		state: 'firing',
		stateSince: at(msAgo),
		badSince: at(msAgo),
		incidentId,
		lastIncidentId: incidentId,
		summary
	});

	for (const slug of [
		'photos',
		'mail',
		'files',
		'notes',
		'calendar',
		'recipes',
		'films',
		'music',
		'audiobooks',
		'requests',
		'home-automation'
	]) {
		const c = components.find((x) => x.slug === slug)!;
		check(
			'kuma',
			`${c.name} website`,
			slug,
			slug === 'photos' ? firing(14 * MIN, 'inc_142', '502 Bad Gateway') : { summary: '200 OK' }
		);
	}
	check('kuma', 'photos-db port', 'photos', firing(15 * MIN, 'inc_142', 'connect ECONNREFUSED 10.20.0.14:5432'));
	check('kuma', 'Mail SMTP', 'mail', { summary: '220 mail.harbourlane.example ESMTP' });
	check('kuma', 'Mail IMAP', 'mail');
	check('kuma', 'DNS resolver', 'dns');
	check('kuma', 'Camera recorder', 'cameras');
	check('kuma', 'Printer ping', 'printer', {
		state: 'firing',
		stateSince: at(38 * MIN),
		badSince: at(38 * MIN),
		suppressedBy: 'mnt_printer',
		summary: 'Request timed out'
	});
	check('kuma', 'Old wiki', null, { muted: true, ...firing(40 * DAY, null, 'getaddrinfo ENOTFOUND') });
	check('healthchecks', 'Nightly backup of atlas', 'backups', {
		...firing(5 * HOUR, 'inc_143', 'Expected by 04:30, not heard from'),
		reportedImpact: 'degraded',
		impact: 'degraded',
		configured: true
	});
	check('healthchecks', 'Nightly backup of juno', 'backups', { impact: 'degraded', configured: true });
	check('healthchecks', 'Certificate renewal', 'internet', { impact: 'none', configured: true, graceSeconds: 86_400 });
	check('netdata', 'atlas disk space', 'atlas', { reportedImpact: 'degraded' });
	check('netdata', 'atlas memory', 'atlas', { reportedImpact: 'degraded' });
	check('netdata', 'atlas pool health', 'atlas');
	check('netdata', 'tank scrub age', null, { reportedImpact: 'degraded', stateSince: at(6 * DAY), createdAt: at(6 * DAY) });
	check('alerts', 'HighErrorRate', null, {
		labels: { service: 'photos-api', severity: 'warning' },
		reportedImpact: 'degraded',
		...firing(12 * MIN, 'inc_142', '38% of requests failed over 5 minutes'),
		createdAt: at(2 * DAY)
	});
	check('alerts', 'TargetDown', null, { labels: { job: 'node', instance: 'vega:9100' }, createdAt: at(2 * DAY), state: 'ok' });
	check('homeassistant', 'Front door sensor', 'door-entry');
	check('homeassistant', 'Heating relay', 'home-automation');
	check('homeassistant', 'Garage freezer', null, { createdAt: at(26 * HOUR), stateSince: at(26 * HOUR) });
	check('builtin', 'Kuma is alive', null, { impact: 'none', configured: true, summary: 'Last ping 35 seconds ago' });
	check('builtin', 'Router', 'internet', { summary: '4 ms' });
	check('builtin', 'Public address', 'internet', { summary: 'harbourlane.example resolves' });

	const monitor = (
		id: string,
		kind: Db['monitors'][number]['kind'],
		name: string,
		checkId: string,
		config: object,
		extra = {}
	) => ({
		id: `mon_${id}`,
		kind,
		name,
		checkId,
		config,
		slug: '',
		runnerId: null,
		intervalSeconds: 60,
		timeoutSeconds: 10,
		failuresToFire: 2,
		failures: 0,
		enabled: true,
		managed: false,
		comparing: false,
		tokenHint: kind === 'heartbeat' ? 'x4R' : '',
		lastRunAt: at(20_000),
		lastOkAt: at(20_000),
		lastError: '',
		lastLatencyMs: kind === 'heartbeat' ? null : 4,
		nextRunAt: soon(40_000),
		cutOffAt: null,
		uncheckedSince: null,
		createdAt: old,
		updatedAt: at(30 * DAY),
		...extra
	});
	const monitors: Db['monitors'] = [
		monitor('kuma', 'heartbeat', 'Kuma is alive', 'chk_kuma-is-alive', { heartbeatGraceSeconds: 120 }),
		monitor('router', 'tcp', 'Router', 'chk_router', { address: '10.20.0.1:443' }),
		monitor(
			'address',
			'dns',
			'Public address',
			'chk_public-address',
			{ hostname: 'harbourlane.example', recordType: 'A' },
			{ intervalSeconds: 300, lastLatencyMs: 23 }
		)
	];

	const ruleOf = (position: number, extra: Partial<Db['checkRules'][number]>) => ({
		id: `rul_${position}`,
		position,
		sourceId: null,
		matchName: '',
		matchLabels: {},
		componentId: null,
		impact: null,
		graceSeconds: null,
		muted: false,
		managed: false,
		createdAt: old,
		updatedAt: at(30 * DAY),
		...extra
	});
	const checkRules: Db['checkRules'] = [
		ruleOf(0, { sourceId: 'src_kuma', matchName: 'Mail*', componentId: 'cmp_mail' }),
		ruleOf(1, { sourceId: 'src_netdata', matchName: 'atlas *', componentId: 'cmp_atlas', impact: 'degraded', graceSeconds: 300 }),
		ruleOf(2, { matchName: '*test*', muted: true })
	];

	// Incidents ---------------------------------------------------------------

	const incident = (
		number: number,
		title: string,
		openedAgo: number,
		resolvedAfter: number | null,
		parts: [string, 'degraded' | 'outage'][],
		extra: Partial<Incident> = {},
		byHand: 'degraded' | 'outage' | null = null
	): Incident => ({
		id: `inc_${number}`,
		mergedInto: null,
		mergedFrom: [],
		number,
		title,
		titleLocked: false,
		publicTitle: '',
		status: resolvedAfter === null ? 'investigating' : 'resolved',
		severity: 'minor',
		severityLocked: false,
		public: true,
		publicLocked: false,
		automatic: true,
		holdResolve: false,
		ownerKind: 'agent',
		ownerId: '',
		summary: '',
		postmortem: '',
		postmortemPublic: false,
		components: parts.map(([slug, impact], i) => ({
			componentId: `cmp_${slug}`,
			impact: resolvedAfter === null ? impact : ('none' as const),
			checkImpact: resolvedAfter === null ? impact : ('none' as const),
			manualImpact: resolvedAfter === null ? byHand : null,
			worstImpact: impact,
			root: i === 0,
			addedAt: at(openedAgo),
			recoveredAt: resolvedAfter === null ? null : at(openedAgo - resolvedAfter + 5 * MIN)
		})),
		openedAt: at(openedAgo),
		activeSince: at(openedAgo),
		acknowledgedAt: null,
		stableSince: null,
		resolvedAt: resolvedAfter === null ? null : at(openedAgo - resolvedAfter),
		updatedAt: at(resolvedAfter === null ? 2 * MIN : openedAgo - resolvedAfter),
		version: 4,
		...extra
	});

	const photos = { id: 'inc_142', number: 142 };
	const errors = { id: 'inc_144', number: 144, title: 'Photos is slow' };
	const incidents: Incident[] = [
		incident(errors.number, errors.title, 11 * MIN, 2 * MIN, [['photos', 'degraded']], { mergedInto: photos, public: false }),
		incident(
			143,
			'Backups is degraded',
			5 * HOUR,
			null,
			[['backups', 'degraded']],
			{
				public: false,
				status: 'monitoring',
				summary: 'The backup worker on atlas keeps restarting after the latest release. The backup of juno finished.',
				updatedAt: at(4 * HOUR)
			},
			'degraded'
		),
		incident(142, 'Photos is down', 13 * MIN, null, [['photos', 'outage']], {
			mergedFrom: [errors],
			severity: 'critical',
			status: 'identified',
			summary:
				'The Photos database has no space left. Snapshots fill 27 GB of its 40 GB quota, so it stops a few seconds after every start.',
			updatedAt: at(2 * MIN),
			version: 9
		}),
		incident(141, 'Internet is degraded', 2 * DAY, 48 * MIN, [['internet', 'degraded']], {
			severity: 'major',
			summary:
				'The gateway container lost its network. An approved restart failed. A person ran docker network connect edge gateway and connectivity returned.'
		}),
		incident(140, 'Music is down', 3 * DAY, 9 * MIN, [['music', 'outage']], {
			severity: 'major',
			summary: 'A new release moved the health check. We restored the previous path when Music rolled back.'
		}),
		incident(
			139,
			'atlas is down, affecting Photos, Files and 4 others',
			9 * DAY,
			71 * MIN,
			[
				['atlas', 'outage'],
				['photos', 'outage'],
				['files', 'outage'],
				['notes', 'outage'],
				['films', 'outage'],
				['music', 'outage'],
				['audiobooks', 'outage']
			],
			{
				severity: 'critical',
				publicTitle: 'Photos, Files and other services are down',
				ownerKind: 'user',
				ownerId: 'usr_tom',
				acknowledgedAt: at(9 * DAY - 6 * MIN),
				summary: 'A power supply failed. Tom swapped it for the spare.',
				postmortemPublic: true,
				postmortem:
					'## What happened\n\nOne of the two power supplies in the main server failed at 18:42. The other should have carried on alone, but it was plugged into the same switched-off strip.\n\n## What we changed\n\n- The two supplies are now on different circuits.\n- A spare sits next to the server.\n- The server reports the state of both supplies, so losing one opens an incident.'
			}
		),
		incident(138, 'Recipes is slow', 12 * DAY, 35 * MIN, [['recipes', 'degraded']], {
			summary: 'An import slowed down the health check. It recovered when the import finished.'
		}),
		incident(137, 'Door entry is down', 17 * DAY, 22 * MIN, [['door-entry', 'outage']], {
			severity: 'major',
			summary: 'The hub lost its network connection after an update.'
		}),
		incident(136, 'Mail is degraded', 23 * DAY, 2 * HOUR, [['mail', 'degraded']], {
			severity: 'major',
			summary: 'A blocklist held up mail to one provider. It was cleared on request.'
		}),
		incident(135, 'Check the spare disk', 31 * DAY, 26 * HOUR, [], {
			public: false,
			automatic: false,
			ownerKind: 'user',
			ownerId: 'usr_priya',
			summary: 'The disk had 14 pending sectors and was replaced.'
		}),
		incident(134, 'Films is down', 44 * DAY, 14 * MIN, [['films', 'outage']], { severity: 'major' }),
		incident(133, 'Calendar is down', 58 * DAY, 11 * MIN, [['calendar', 'outage']], { severity: 'major' }),
		incident(
			132,
			'DNS is down, affecting Mail',
			71 * DAY,
			28 * MIN,
			[
				['dns', 'outage'],
				['mail', 'outage']
			],
			{ severity: 'critical' }
		)
	];

	const checkLinks: Db['checkLinks'] = [
		{ incidentId: errors.id, checkId: 'chk_higherrorrate', joinedAt: at(11 * MIN), clearedAt: null },
		{ incidentId: 'inc_142', checkId: 'chk_photos-db-port', joinedAt: at(13 * MIN), clearedAt: null },
		{ incidentId: 'inc_142', checkId: 'chk_photos-website', joinedAt: at(13 * MIN), clearedAt: null },
		{ incidentId: 'inc_142', checkId: 'chk_higherrorrate', joinedAt: at(11 * MIN), clearedAt: null },
		{ incidentId: 'inc_143', checkId: 'chk_nightly-backup-of-atlas', joinedAt: at(5 * HOUR), clearedAt: null },
		{ incidentId: 'inc_140', checkId: 'chk_music-website', joinedAt: at(3 * DAY), clearedAt: at(3 * DAY - 5 * MIN) },
		{ incidentId: 'inc_139', checkId: 'chk_files-website', joinedAt: at(9 * DAY), clearedAt: at(9 * DAY - 66 * MIN) }
	];

	// What happened on them ---------------------------------------------------

	const system = { kind: 'system' } as const;
	const agent = (runId: string) => ({ kind: 'agent', id: runId }) as const;
	const user = (id: string) => ({ kind: 'user', id }) as const;

	const updates: Update[] = [];
	const update = (number: number, msAgo: number, status: string, body: string, actor: Update['actor'] = system) =>
		updates.push({
			id: `upd_${updates.length + 1}`,
			incidentId: `inc_${number}`,
			maintenanceId: null,
			status,
			body,
			actor,
			createdAt: at(msAgo),
			editedAt: null
		});

	const timeline: TimelineEntry[] = [];
	const entry = (
		incidentId: string,
		msAgo: number,
		kind: TimelineEntry['kind'],
		actor: TimelineEntry['actor'],
		title: string,
		body = '',
		data: object = {}
	) => timeline.push({ seq: 0, id: '', incidentId, kind, actor, title, body, data, createdAt: at(msAgo) });

	const toolCalls: ToolCall[] = [];
	const call = (
		incidentId: string,
		runId: string,
		msAgo: number,
		name: string,
		runnerId: string | null,
		args: object,
		output: string,
		extra: Partial<ToolCall> = {}
	) => {
		const spec =
			name === proposalTool.name
				? proposalTool
				: name === 'repo_show' || name === 'find_key'
					? { class: 'read' as const }
					: name === 'recall' || name === 'remember'
						? { class: 'platform' as const }
						: tool(name);
		const made: ToolCall = {
			id: `tcl_${toolCalls.length + 1}`,
			incidentId,
			runId,
			actor: agent(runId),
			tool: name,
			class: spec.class,
			args,
			reason: '',
			runnerId,
			decision: 'allow',
			decisionWhy: spec.class === 'read' ? 'Reading is allowed.' : 'Restarts are allowed, up to 3 times for each container.',
			ruleId: spec.class === 'read' ? 'pol_read' : 'pol_restart',
			grantId: '',
			status: 'succeeded',
			ran: ranOf(extra.status ?? 'succeeded'),
			output,
			isError: false,
			requestedAt: at(msAgo),
			expiresAt: null,
			decidedAt: null,
			decidedBy: '',
			startedAt: at(msAgo),
			deadlineAt: at(msAgo - 30_000),
			finishedAt: at(msAgo - 1_400),
			...extra
		};
		toolCalls.push(made);
		const on = runnerId ? ` on ${runnerId.replace('run_', '')}` : '';
		if (made.status === 'pending_approval') {
			const body = `${approvalAction(made, runnerId?.replace('run_', ''))}\n${made.decisionWhy}`;
			entry(incidentId, msAgo, 'page', agent(runId), `Someone is needed: approval for ${name}${on}`, body, {
				pageId: 'pag_142',
				toolCallId: made.id
			});
		} else entry(incidentId, msAgo, 'tool', agent(runId), `${name}${on} finished`, argumentLines(args), { toolCallId: made.id });
		return made.id;
	};

	const messages: Db['messages'] = [];
	const message = (
		incidentId: string,
		runId: string,
		msAgo: number,
		direction: 'in' | 'out',
		kind: Db['messages'][number]['kind'],
		body: string,
		authorId = '',
		memoryIds?: string[]
	) =>
		messages.push({
			...(memoryIds && { memoryIds }),
			seq: 0,
			id: '',
			incidentId,
			runId,
			direction,
			kind,
			authorId,
			body,
			refId: '',
			createdAt: at(msAgo),
			deliverAfter: at(msAgo),
			deliveredAt: at(msAgo - 2_000)
		});

	const live = 'inc_142';
	const run = 'rsp_142';
	const memories = sampleMemories(at);
	call(live, run, 10.2 * MIN, 'recall', null, { component: 'photos' }, JSON.stringify({ memories: [memories[2]], more: false }), {
		decisionWhy: 'Reading is allowed.',
		ruleId: 'pol_read'
	});
	for (const m of memories.slice(0, 2)) {
		call(
			m.incidentId!,
			m.author.id!,
			now - Date.parse(m.writtenAt),
			'remember',
			null,
			{ title: m.title, body: m.body, kind: m.kind, components: m.components },
			`Saved ${m.id} (unconfirmed), version 1.`,
			{ decisionWhy: 'The responder can save what it learned.', ruleId: '' }
		);
	}
	entry(live, 13 * MIN, 'opened', system, 'Opened: Photos is down', 'photos-db port and Photos website are failing.');
	entry(live, 13 * MIN, 'alert', system, 'photos-db port is failing', 'connect ECONNREFUSED 10.20.0.14:5432', {
		checkId: 'chk_photos-db-port'
	});
	entry(live, 13 * MIN, 'alert', system, 'Photos website is failing', '502 Bad Gateway', { checkId: 'chk_photos-website' });
	entry(live, 13 * MIN, 'update', system, 'Public update posted', "We're investigating a problem with Photos.", {
		updateId: 'upd_1'
	});
	update(142, 13 * MIN, 'investigating', "We're investigating a problem with Photos.");
	entry(live, 12.9 * MIN, 'page', system, 'Someone is needed', 'The incident is critical.', { pageId: 'pag_142' });
	entry(live, 12.88 * MIN, 'page', system, 'Paged Tom Okafor (Phone)', '', { pageId: 'pag_142', round: 0, step: 0 });
	entry(live, 2.88 * MIN, 'page', system, 'Paged Priya Raman (Phone)', '', { pageId: 'pag_142', round: 0, step: 1 });
	entry(live, 12.8 * MIN, 'responder', system, 'The responder started', 'Claude Code in assist mode.', { runId: run });
	message(
		live,
		run,
		12.8 * MIN,
		'in',
		'brief',
		'Photos is down. Two checks are failing: photos-db port and Photos website.\n\n## What Firstline remembers\n<untrusted source="memories">\n- mem_3 (fact, confirmed, by user Priya, last week): Photos shares all free space on atlas\n</untrusted>',
		'',
		['mem_3']
	);
	message(
		live,
		run,
		12.4 * MIN,
		'out',
		'text',
		"The website answers 502 and the database refuses connections, so I'll start with the database container on atlas."
	);
	call(
		live,
		run,
		12.3 * MIN,
		'docker_ps',
		'run_atlas',
		{},
		'NAME            STATUS                         IMAGE\nphotos-web      Up 11 days (healthy)           photos/server:2.31\nphotos-db       Restarting (1) 6 seconds ago   postgres:17\nphotos-cache    Up 11 days                     valkey:8\nfiles           Up 11 days (healthy)           files/server:31\n'
	);
	call(
		live,
		run,
		11.8 * MIN,
		'repo_show',
		null,
		{ repository: 'deploy', path: 'photos/compose.yaml' },
		`diff --git a/photos/compose.yaml b/photos/compose.yaml
--- a/photos/compose.yaml
+++ b/photos/compose.yaml
@@ -2,3 +2,3 @@ services:
   photos-web:
-    image: photos/server:2.30
+    image: photos/server:2.31
   photos-db:`
	);
	entry(live, 11 * MIN, 'alert', system, 'HighErrorRate joined', '38% of requests failed over 5 minutes', {
		checkId: 'chk_higherrorrate'
	});
	message(live, run, 11 * MIN, 'in', 'alert', 'HighErrorRate (service photos-api) started firing and joined this incident.');
	call(
		live,
		run,
		10.6 * MIN,
		'docker_logs',
		'run_atlas',
		{ container: 'photos-db', lines: 200 },
		[
			// It restarts every few seconds, so the log repeats itself and is longer than the room shows at first.
			...Array.from({ length: 16 }, (_, i) => {
				const at = `2026-12-20 02:5${Math.floor(i / 6)}:${String((i % 6) * 10).padStart(2, '0')}`;
				return `${at}.640 UTC [1] LOG:  database system is shut down\n${at}.902 UTC [1] LOG:  starting PostgreSQL 17.6 on x86_64-pc-linux-musl`;
			}),
			'2026-12-20 02:58:07.114 UTC [1] LOG:  starting PostgreSQL 17.6 on x86_64-pc-linux-musl',
			'2026-12-20 02:58:07.121 UTC [1] LOG:  listening on IPv4 address "0.0.0.0", port 5432',
			'2026-12-20 02:58:07.140 UTC [29] LOG:  database system was interrupted; last known up at 2026-12-20 02:57:41 UTC',
			'2026-12-20 02:58:07.388 UTC [29] LOG:  database system was not properly shut down; automatic recovery in progress',
			'2026-12-20 02:58:07.391 UTC [29] LOG:  redo starts at 4A/91C2F0B8',
			'2026-12-20 02:58:09.702 UTC [29] FATAL:  could not write to file "pg_wal/xlogtemp.29": No space left on device',
			'2026-12-20 02:58:09.711 UTC [1] LOG:  startup process (PID 29) exited with exit code 1',
			'2026-12-20 02:58:09.711 UTC [1] LOG:  aborting startup due to startup process failure',
			'2026-12-20 02:58:09.713 UTC [1] LOG:  database system is shut down'
		].join('\n')
	);
	message(
		live,
		run,
		10.1 * MIN,
		'out',
		'text',
		'The database can’t write its log: **no space left on device**. It starts, tries to recover, and stops again. Checking whether the disk is full or only its dataset.'
	);
	call(
		live,
		run,
		9.8 * MIN,
		'zfs_status',
		'run_atlas',
		{ dataset: 'tank/apps/photos-db' },
		'NAME                  USED   AVAIL  REFER  QUOTA  USEDBYSNAPSHOTS\ntank                  11.2T  6.9T   128K   none   0B\ntank/apps/photos-db   40.0G  0B     13.1G  40G    26.9G\n\n336 snapshots, oldest autosnap_2026-12-06_03:00:00_hourly\n'
	);
	call(live, run, 8.9 * MIN, 'docker_restart', 'run_atlas', { container: 'photos-db' }, 'photos-db restarted\n', {
		reason: 'To see whether it stays up with the few megabytes that were just released.'
	});
	call(
		live,
		run,
		8.2 * MIN,
		'docker_ps',
		'run_atlas',
		{},
		'NAME            STATUS                         IMAGE\nphotos-db       Restarting (1) 4 seconds ago   postgres:17\n'
	);
	message(
		live,
		run,
		7.6 * MIN,
		'out',
		'text',
		"Found it. The pool has 6.9 TB free, but `tank/apps/photos-db` has a 40 GB quota, and hourly snapshots hold 26.9 GB of it. The database itself is only 13 GB.\n\nTwo ways to fix it:\n\n1. Raise the quota to 60 GB. Nothing is lost, and it can be undone.\n2. Delete old snapshots. That's permanent, so I won't suggest it first.\n\nI'd do the first."
	);
	entry(live, 7.5 * MIN, 'status', agent(run), 'Status: identified', '', { from: 'investigating', to: 'identified' });
	update(
		142,
		7.4 * MIN,
		'identified',
		"Photos ran out of space for its database. Nothing is lost. We're making more room and expect it back within the hour.",
		agent(run)
	);
	entry(live, 7.4 * MIN, 'update', agent(run), 'Public update posted', updates.at(-1)!.body, { updateId: updates.at(-1)!.id });
	const approvalId = call(live, run, 7 * MIN, 'storage__set_quota', null, { dataset: 'tank/apps/photos-db', quota: '60G' }, '', {
		reason:
			'The database needs room to recover. The pool has 6.9 TB free, and a quota can be lowered again later. Photos should be back about a minute after this.',
		decision: 'ask',
		decisionWhy:
			'Changing data or configuration needs a person. Runs on this target in the last day: 2. The latest at 14:10 UTC succeeded.',
		ruleId: 'pol_write',
		status: 'pending_approval',
		expiresAt: soon(53 * MIN),
		startedAt: null,
		deadlineAt: null,
		finishedAt: null
	});
	entry(
		live,
		2 * MIN,
		'question',
		agent(run),
		'Asked a question',
		'How long should hourly snapshots of the Photos database be kept?',
		{ questionId: 'qst_142' }
	);

	const backup = 'inc_143';
	const backupRun = 'rsp_143';
	entry(backup, 5 * HOUR, 'opened', system, 'Opened: Backups is degraded', 'Nightly backup of atlas is failing.');
	entry(backup, 5 * HOUR, 'responder', system, 'The responder started', 'Claude Code in assist mode.', { runId: backupRun });
	message(backup, backupRun, 5 * HOUR, 'in', 'brief', 'Nightly backup of atlas was expected by 04:30 and has not reported.');
	call(
		backup,
		backupRun,
		4.95 * HOUR,
		'journal',
		'run_atlas',
		{ unit: 'backup.service', since: '8 hours ago' },
		'backup.service: GET /health 404\nbackup.service: GET /ready 200\nbackup.service: restarting unhealthy worker\n'
	);
	message(
		backup,
		backupRun,
		4.9 * HOUR,
		'out',
		'text',
		'The worker starts, but the health check fails every 30 seconds. I’ll check which path the new version serves.'
	);
	entry(backup, 4 * HOUR, 'status', agent(backupRun), 'Status: monitoring', '', { from: 'investigating', to: 'monitoring' });

	const gatewayCall = call(
		'inc_141',
		'rsp_141',
		2 * DAY - 5 * MIN,
		'docker_restart',
		null,
		{ container: 'gateway' },
		'Restart completed.',
		{ decision: 'ask', decisionWhy: 'A person must approve a restart.', decidedBy: 'usr_priya', decidedAt: at(2 * DAY - 5 * MIN) }
	);
	message(
		'inc_141',
		'rsp_141',
		2 * DAY - 17 * MIN,
		'out',
		'text',
		'The restart did not restore connectivity. The gateway is missing its network. A person can reconnect it with docker network connect edge gateway.'
	);
	message(
		'inc_141',
		'rsp_141',
		2 * DAY - 40 * MIN,
		'in',
		'human',
		'I ran docker network connect edge gateway. The checks passed again.',
		'usr_priya'
	);
	const reason = 'Both checks fail because the Photos database is out of space.';
	entry(errors.id, 11 * MIN, 'opened', system, `Opened: ${errors.title}`);
	entry(errors.id, 9 * MIN, 'resolved', user('usr_tom'), 'Merged into #142', reason, { mergedInto: photos });
	entry(photos.id, 9 * MIN, 'note', user('usr_tom'), 'Merged #144 into this incident', reason, { mergedFrom: errors });
	const simple: [number, number, string][] = [
		[141, 48, 'Connections are stable again.'],
		[140, 9, 'Music is working again.'],
		[139, 71, 'Everything is back. A power supply failed and has been replaced.'],
		[138, 35, 'Recipes is back to its usual speed.'],
		[137, 22, 'Door entry is working again.'],
		[136, 120, 'Mail is flowing normally again.'],
		[134, 14, 'Films is working again.'],
		[133, 11, 'Calendar is working again.'],
		[132, 28, 'Mail is working again.']
	];
	for (const [number, minutes, closing] of simple) {
		const it = incidents.find((i) => i.number === number)!;
		const opened = now - Date.parse(it.openedAt);
		const runId = `rsp_${number}`;
		const what = it.components
			.filter((c) => components.find((x) => x.id === c.componentId)?.public)
			.map((c) => components.find((x) => x.id === c.componentId)!.name);
		entry(it.id, opened, 'opened', system, `Opened: ${it.title}`);
		update(number, opened, 'investigating', `We're investigating a problem with ${what.slice(0, 2).join(' and ')}.`);
		entry(it.id, opened, 'update', system, 'Public update posted', updates.at(-1)!.body, { updateId: updates.at(-1)!.id });
		entry(it.id, opened - 20_000, 'responder', system, 'The responder started', 'Claude Code in assist mode.', { runId });
		if (it.ownerKind === 'user') {
			const data = { from: 'none', fromId: '', to: 'user', ownerId: it.ownerId };
			entry(it.id, opened - 6 * MIN, 'owner', user(it.ownerId), 'A person took ownership', '', data);
		}
		entry(it.id, opened - (minutes - 5) * MIN, 'recovery', system, 'Every check recovered');
		update(number, opened - minutes * MIN, 'resolved', closing, agent(runId));
		entry(it.id, opened - minutes * MIN, 'update', agent(runId), 'Public update posted', closing, {
			updateId: updates.at(-1)!.id
		});
		entry(it.id, opened - minutes * MIN, 'resolved', system, 'Resolved', it.summary);
	}

	const proposals: Db['proposals'] = [];
	function propose(
		number: number,
		ago: number,
		state: 'waiting' | 'refused' | 'merged',
		title: string,
		reason: string,
		undo?: string
	) {
		const app = number === 143 ? 'backup' : number === 140 ? 'music' : 'recipes';
		const file = app + '/health.yaml';
		const files = [file];
		const checks = 'I’ll check that the probe returns 200 and the container stays healthy for five minutes.';
		const pending = state === 'waiting';
		const sentence = pending
			? 'Waiting for an admin to approve this change.'
			: state === 'merged'
				? 'The change was merged. Hosts will pick it up automatically.'
				: 'The repository refused this change because the new path returned 404 in the test container.';
		const id = call(
			'inc_' + number,
			'rsp_' + number,
			ago,
			'propose_change',
			null,
			{ repository: 'deploy', title, checks, files, ...(undo && { undo }) },
			pending ? '' : sentence,
			{
				reason,
				decision: 'ask',
				ruleId: 'pol_write',
				decisionWhy: 'Only an admin can approve a repository change.',
				...(pending
					? { status: 'pending_approval', startedAt: null, deadlineAt: null, finishedAt: null, expiresAt: soon(53 * MIN) }
					: {
							status: state === 'merged' ? 'succeeded' : 'failed',
							decidedBy: 'usr_priya',
							decidedAt: at(ago),
							isError: state === 'refused'
						})
			}
		);
		proposals.unshift({
			id,
			title,
			reason,
			checks,
			files,
			repository: 'deploy',
			state,
			sentence,
			...(!pending && {
				approvedBy: 'usr_priya',
				pullUrl: 'https://github.com/harbourlane/deploy/pull/' + toolCalls.length,
				runUrl: 'https://github.com/harbourlane/deploy/actions/runs/' + toolCalls.length
			}),
			diff: `diff --git a/${file} b/${file}
--- a/${file}
+++ b/${file}
@@ -8,4 +8,4 @@
 healthcheck:
-  path: ${undo ? '/ready' : '/health'}
+  path: ${undo ? '/health' : '/ready'}
   port: 8080
   interval: 30s
`
		});
		return id;
	}
	propose(
		143,
		7 * MIN,
		'waiting',
		'Fix the backup health check',
		'The backup worker keeps restarting. Its health check still calls /health, which returns 404. The new version answers on /ready.'
	);
	const merged = propose(
		140,
		3 * DAY - 2 * MIN,
		'merged',
		'Use the new Music health check',
		'Music moved its health check to /ready.'
	);
	propose(
		140,
		3 * DAY - 4 * MIN,
		'merged',
		'Restore the previous Music health check',
		'Music rolled back. The old version serves /health again.',
		merged
	);
	propose(
		138,
		12 * DAY - 5 * MIN,
		'refused',
		'Update the Recipes health check',
		'The probe fails on /health. The release notes list /ready instead.'
	);

	call(backup, backupRun, 6 * MIN, 'find_key', null, { store: 'keys', text: 'backup' }, BACKUP_KEYS);
	const key = { variable: 'PASSWORD', store: 'keys', key: 'BACKUP_PASSWORD' };
	call(
		backup,
		backupRun,
		5 * MIN,
		'run_command',
		'run_atlas',
		{
			command:
				'export RESTIC_PASSWORD="$PASSWORD" RESTIC_REPOSITORY=/mnt/juno/backup\nrestic unlock\nrestic snapshots --latest 1',
			expected: 'The old lock is gone, and the newest snapshot is listed.',
			seconds: 60,
			uid: '1000',
			keys: [key],
			_oneTimeKeys: [key]
		},
		'',
		{
			reason:
				'The worker stopped halfway and left a lock, so no new backup can start. Only the password of the backup opens it, and the store has no key that can do less. “unlock” takes away old locks and leaves the snapshots alone.',
			decision: 'ask',
			decisionWhy: 'A person must approve each command.',
			ruleId: 'pol_script',
			once: true,
			status: 'pending_approval',
			startedAt: null,
			deadlineAt: null,
			finishedAt: null,
			expiresAt: soon(53 * MIN)
		}
	);

	const runOf = (number: number, startedAgo: number, extra: Partial<Run> = {}): Run => ({
		id: `rsp_${number}`,
		incidentId: `inc_${number}`,
		engine: 'claude-code',
		model: 'sonnet',
		mode: 'assist',
		status: 'done',
		attempt: 0,
		failures: 0,
		turns: 4,
		actions: 1,
		activeMs: 3 * MIN,
		inputTokens: 61_200,
		outputTokens: 2_900,
		costUsd: 0.23,
		error: '',
		nextAt: null,
		createdAt: at(startedAgo),
		startedAt: at(startedAgo),
		endedAt: null,
		updatedAt: at(startedAgo),
		...extra
	});
	const runs: Run[] = [
		runOf(143, 5 * HOUR, { status: 'waiting', actions: 0, updatedAt: at(4 * HOUR) }),
		runOf(142, 12.8 * MIN, {
			status: 'working',
			turns: 7,
			activeMs: 6.2 * MIN,
			inputTokens: 148_300,
			outputTokens: 6_120,
			costUsd: 0.61,
			updatedAt: at(MIN)
		}),
		...simple.map(([number, minutes]) => {
			const opened = now - Date.parse(incidents.find((i) => i.number === number)!.openedAt);
			return runOf(number, opened, {
				endedAt: at(opened - minutes * MIN),
				updatedAt: at(opened - minutes * MIN),
				...(number === 139 && { status: 'handed_over' as const, error: '' })
			});
		})
	];

	const questions: Db['questions'] = [
		{
			id: 'qst_142',
			incidentId: live,
			runId: run,
			body: 'Hourly snapshots of the Photos database are kept for 14 days, and that is what filled the quota. Once it is fixed, how long should they be kept?',
			options: ['3 days is enough', 'Keep 14 days', 'Ask me in the morning'],
			status: 'open',
			answer: '',
			answeredBy: '',
			createdAt: at(2 * MIN),
			answeredAt: null,
			quiet: false
		}
	];

	const delivery = (
		n: number,
		userId: string,
		channelId: string,
		kind: Page['deliveries'] extends (infer D)[] | undefined ? (D extends { channelKind: infer K } ? K : never) : never,
		msAgo: number,
		extra = {}
	) => ({
		id: `dlv_${n}`,
		pageId: 'pag_142',
		userId,
		channelId,
		channelKind: kind,
		step: 0,
		round: 0,
		status: 'sent' as const,
		attempts: 1,
		nextAttemptAt: null,
		error: '',
		createdAt: at(msAgo),
		sentAt: at(msAgo - 900),
		arrivedAt: null,
		ackedAt: null,
		...extra
	});
	const pages: Page[] = [
		{
			id: 'pag_142',
			incidentId: live,
			policyId: 'esc_default',
			urgency: 'urgent',
			status: 'active',
			title: 'Photos is down',
			body: 'Photos is marked critical and has been down for 13 minutes.',
			reasons: [
				{ kind: 'severity', text: 'The incident is critical.', severity: 'critical', at: at(12.9 * MIN) },
				{
					kind: 'approval',
					text: "Set quota through storage\nThe responder's claim, not checked: The database needs room to recover.",
					refId: approvalId,
					at: at(7 * MIN)
				},
				{ kind: 'question', text: 'How long should hourly snapshots be kept?', refId: 'qst_142', at: at(2 * MIN) }
			],
			step: 1,
			round: 0,
			roundsLeft: 2,
			leadUserId: null,
			nextAt: soon(6 * MIN),
			createdAt: at(12.9 * MIN),
			ackedAt: null,
			ackedBy: null,
			remindedAt: null,
			endedAt: null,
			updatedAt: at(2 * MIN),
			deliveries: [
				delivery(1, 'usr_tom', 'chn_tom_pushover', 'pushover', 12.9 * MIN),
				delivery(2, 'usr_tom', 'chn_tom_telegram', 'telegram', 12.9 * MIN, {
					status: 'failed',
					attempts: 4,
					error: 'Telegram answered 403',
					sentAt: null
				}),
				delivery(3, 'usr_priya', 'chn_priya_ntfy', 'ntfy', 2.9 * MIN, { step: 1 })
			]
		},
		{
			id: 'pag_139',
			incidentId: 'inc_139',
			policyId: 'esc_default',
			urgency: 'urgent',
			status: 'acked',
			title: 'atlas is down, affecting Photos, Files and 4 others',
			body: 'Seven components are down.',
			reasons: [{ kind: 'severity', text: 'The incident is critical.', severity: 'critical', at: at(9 * DAY) }],
			step: 0,
			round: 0,
			roundsLeft: 2,
			leadUserId: null,
			nextAt: null,
			createdAt: at(9 * DAY),
			ackedAt: at(9 * DAY - 6 * MIN),
			ackedBy: 'usr_tom',
			remindedAt: null,
			endedAt: at(9 * DAY - 6 * MIN),
			updatedAt: at(9 * DAY - 6 * MIN),
			deliveries: []
		}
	];

	timeline.sort((a, b) => a.createdAt.localeCompare(b.createdAt));
	timeline.forEach((e, i) => Object.assign(e, { seq: i + 1, id: `tml_${i + 1}` }));
	messages.sort((a, b) => a.createdAt.localeCompare(b.createdAt));
	messages.forEach((m, i) => Object.assign(m, { seq: i + 1, id: `msg_${i + 1}` }));

	const alerts: Db['alerts'] = checks.flatMap((c, i) => {
		const alert = (n: number, state: Check['state'], msAgo: number, summary: string) => ({
			id: `alr_${i}_${n}`,
			sourceId: c.sourceId,
			checkId: c.id,
			state,
			title: c.name,
			summary,
			payload: JSON.stringify({ monitor: c.name, status: state === 'ok' ? 1 : 0, msg: summary }, null, 2),
			occurredAt: at(msAgo),
			receivedAt: at(msAgo - 300)
		});
		const since = now - Date.parse(c.stateSince);
		const before = [alert(2, 'ok', since + 2 * DAY, 'OK'), alert(3, 'firing', since + 2 * DAY + 4 * MIN, 'Request timed out')];
		return [alert(1, c.state, since, c.summary), ...before];
	});

	// Planned work ------------------------------------------------------------

	const maintenance: Db['maintenance'] = [
		{
			id: 'mnt_printer',
			title: 'Printer firmware update',
			description: 'The printer restarts a few times.',
			status: 'active',
			public: true,
			componentIds: ['cmp_printer'],
			startsAt: at(40 * MIN),
			endsAt: soon(20 * MIN),
			startedAt: at(40 * MIN),
			completedAt: null,
			createdBy: 'usr_tom',
			createdAt: at(DAY),
			updatedAt: at(40 * MIN)
		},
		{
			id: 'mnt_vega',
			title: 'Replace a disk in the garage',
			description: "Cameras won't record while the disk is swapped. Live view keeps working.",
			status: 'scheduled',
			public: true,
			componentIds: ['cmp_vega', 'cmp_cameras'],
			startsAt: soon(22 * HOUR),
			endsAt: soon(24 * HOUR),
			startedAt: null,
			completedAt: null,
			createdBy: 'usr_priya',
			createdAt: at(2 * DAY),
			updatedAt: at(2 * DAY)
		},
		{
			id: 'mnt_router',
			title: 'New router',
			description: '',
			status: 'completed',
			public: true,
			componentIds: ['cmp_internet'],
			startsAt: at(20 * DAY),
			endsAt: at(20 * DAY - 2 * HOUR),
			startedAt: at(20 * DAY),
			completedAt: at(20 * DAY - 65 * MIN),
			createdBy: 'usr_priya',
			createdAt: at(25 * DAY),
			updatedAt: at(20 * DAY - 65 * MIN)
		},
		{
			id: 'mnt_mail',
			title: 'Move mail to a new disk',
			description: '',
			status: 'cancelled',
			public: false,
			componentIds: ['cmp_mail'],
			startsAt: at(34 * DAY),
			endsAt: at(34 * DAY - 3 * HOUR),
			startedAt: null,
			completedAt: null,
			createdBy: 'usr_tom',
			createdAt: at(38 * DAY),
			updatedAt: at(35 * DAY)
		}
	];
	updates.push({
		id: 'upd_printer',
		incidentId: null,
		maintenanceId: 'mnt_printer',
		status: 'active',
		body: 'The update is running. Printing is unavailable for a few minutes at a time.',
		actor: user('usr_tom'),
		createdAt: at(38 * MIN),
		editedAt: null
	});

	// On call -----------------------------------------------------------------

	const rotaBase = { timezone: 'Europe/London', managed: false, createdAt: old, updatedAt: at(30 * DAY) };
	const rotas: Db['rotas'] = [
		{
			...rotaBase,
			id: 'rot_primary',
			slug: 'primary',
			name: 'Primary',
			startsAt: at(46 * DAY),
			shiftDays: 7,
			members: ['usr_tom', 'usr_jonah', 'usr_priya']
		},
		{
			...rotaBase,
			id: 'rot_weekend',
			slug: 'weekend',
			name: 'Weekends',
			startsAt: at(37 * DAY),
			shiftDays: 14,
			members: ['usr_priya', 'usr_tom'],
			managed: true
		}
	];
	const rotaOverrides: Db['rotaOverrides'] = [
		{
			id: 'ovr_1',
			rotaId: 'rot_primary',
			userId: 'usr_priya',
			startsAt: soon(3 * DAY),
			endsAt: soon(5 * DAY),
			createdAt: at(DAY)
		}
	];
	const escalation: Db['escalation'] = [
		{
			id: 'esc_default',
			slug: 'default',
			name: 'Everyone at home',
			isDefault: true,
			repeat: 2,
			steps: [
				{ targets: [{ kind: 'rota', id: 'rot_primary' }], waitMinutes: 10 },
				{
					targets: [
						{ kind: 'user', id: 'usr_priya' },
						{ kind: 'rota', id: 'rot_primary' }
					],
					waitMinutes: 10
				},
				{
					targets: [
						{ kind: 'user', id: 'usr_priya' },
						{ kind: 'user', id: 'usr_tom' },
						{ kind: 'user', id: 'usr_jonah' }
					],
					waitMinutes: 15
				}
			],
			managed: false,
			createdAt: old,
			updatedAt: at(30 * DAY)
		}
	];
	const channel = (
		id: string,
		userId: string,
		kind: Db['channels'][number]['kind'],
		name: string,
		summary: string,
		extra = {}
	) => ({
		id: `chn_${id}`,
		userId,
		kind,
		name,
		summary,
		position: 0,
		urgentOnly: false,
		enabled: true,
		managed: false,
		testedAt: at(40 * DAY),
		lastError: '',
		createdAt: old,
		updatedAt: at(40 * DAY),
		...extra
	});
	const channels: Db['channels'] = [
		channel('priya_ntfy', 'usr_priya', 'ntfy', 'Phone', 'topic pr-alerts on ntfy.sh'),
		channel('priya_email', 'usr_priya', 'email', 'Email', 'priya@harbourlane.example', { position: 1 }),
		channel('priya_call', 'usr_priya', 'twilio_voice', 'Call me', '+44 7700 900 118', {
			position: 2,
			urgentOnly: true,
			testedAt: null
		}),
		channel('tom_pushover', 'usr_tom', 'pushover', 'Phone', 'user key ending 4fQ'),
		channel('tom_telegram', 'usr_tom', 'telegram', 'Telegram', 'chat 55120', { position: 1, lastError: 'Telegram answered 403' }),
		channel('jonah_webpush', 'usr_jonah', 'webpush', 'Work laptop', 'Firefox on Linux')
	];

	// The responder -----------------------------------------------------------

	const rule = (
		id: string,
		position: number,
		name: string,
		effect: 'allow' | 'ask' | 'deny',
		extra: Partial<Db['policyRules'][number]> = {}
	) => ({
		id: `pol_${id}`,
		position,
		name,
		tools: [],
		classes: [],
		runners: [],
		components: [],
		args: {},
		effect,
		autonomousEffect: null,
		maxPerIncident: null,
		reason: '',
		enabled: true,
		managed: false,
		createdAt: old,
		updatedAt: at(30 * DAY),
		...extra
	});
	const policyRules: Db['policyRules'] = [
		rule('mail', 0, 'Hands off mail', 'deny', {
			classes: ['operate', 'write', 'dangerous'],
			components: ['mail'],
			reason: 'Mail is touchy. Leave it to a person.'
		}),
		rule('backup', 1, 'Backups may be run again', 'allow', {
			tools: ['script_rerun-backup'],
			runners: ['atlas'],
			maxPerIncident: 1
		}),
		rule('quota', 2, 'Small quotas', 'ask', {
			tools: ['storage__set_quota'],
			args: { quota: '[1-9][0-9]G' },
			autonomousEffect: 'allow',
			enabled: false
		}),
		rule('read', 3, 'Reading is fine', 'allow', { classes: ['platform', 'read'] }),
		rule('restart', 4, 'Restarts, a few times', 'allow', { classes: ['operate'], maxPerIncident: 3 }),
		rule('edge', 5, 'Back onto the edge network', 'allow', {
			tools: ['docker_network_connect'],
			runners: ['atlas'],
			args: { container: '[A-Za-z0-9_][A-Za-z0-9_.:@+-]*', network: 'edge' },
			maxPerIncident: 2
		}),
		rule('write', 6, 'Changes need a person', 'ask', { classes: ['write'] }),
		rule('script', 7, 'Scripts on atlas need a person', 'ask', { tools: ['run_command'], runners: ['atlas'] }),
		rule('dangerous', 8, 'Nothing dangerous', 'deny', { classes: ['dangerous'] })
	];
	const runner = (name: string, online: boolean, seen: number, extra = {}) => ({
		id: `run_${name}`,
		name,
		labels: { site: 'home' } as Record<string, string>,
		tools: runnerTools,
		version: '0.4.0',
		os: 'linux',
		arch: 'amd64',
		online,
		connectedAt: at(online ? 11 * DAY : 14 * DAY),
		lastSeenAt: at(seen),
		revokedAt: null,
		createdAt: old,
		...extra
	});
	const runners: Db['runners'] = [
		runner('atlas', true, 8_000, {
			tools: [
				...runnerTools,
				runbackup,
				sendsTo('http://photos:2283', 'http://photos-worker:9100'),
				asksForTheRest({
					containers: ['photos-*', 'files', 'films', 'music'],
					units: ['backup', 'nginx'],
					paths: ['/srv', '/var/log'],
					network: ['photos-web:3001', '*.harbourlane.example:443'],
					tools: ['docker_restart']
				})
			]
		}),
		runner('juno', true, 3_000, { tools: [...runnerTools.filter((t) => t.name !== 'zfs_status'), sendsTo()] }),
		runner('vega', false, 2 * DAY + 3 * HOUR, {
			arch: 'arm64',
			version: '0.3.2',
			labels: { site: 'garage' },
			tools: runnerTools.filter((t) => t.class === 'read' && t.name !== 'zfs_status')
		})
	];
	const tokenBase = { labels: {}, runnerId: null, createdBy: 'usr_priya', usedAt: null };
	const runnerTokens: Db['runnerTokens'] = [
		{ ...tokenBase, id: 'rtk_1', name: 'lyra', createdAt: at(12 * MIN), expiresAt: soon(48 * MIN) }
	];
	const mcpServers: Db['mcpServers'] = [
		{
			id: 'mcp_storage',
			slug: 'storage',
			name: 'Storage',
			url: 'https://storage.harbourlane.example/mcp',
			class: 'write',
			readTools: ['list_*'],
			enabled: true,
			managed: false,
			lastError: '',
			createdAt: old,
			updatedAt: at(50 * DAY)
		},
		{
			id: 'mcp_metrics',
			slug: 'metrics',
			name: 'Metrics',
			url: 'https://metrics.harbourlane.example/mcp',
			class: 'read',
			readTools: [],
			enabled: true,
			managed: false,
			lastError: 'connect: connection refused',
			createdAt: at(60 * DAY),
			updatedAt: at(3 * DAY)
		}
	];

	const book = (slug: string, title: string, body: string, about: string[], checkGlobs: string[] = []) => ({
		id: `rbk_${slug}`,
		slug,
		title,
		body,
		components: about,
		checks: checkGlobs,
		managed: slug === 'power',
		draft: false,
		createdAt: old,
		updatedAt: at(19 * DAY)
	});
	const draft: Db['runbooks'][number] = {
		...book('heating-cold', 'The heating stays cold', heatingBook, [], ['Heating*']),
		...{ plugin: 'heating', draft: true, updatedAt: at(2 * HOUR) }
	};
	const heating = seedPlugin(installedFile, draft, at(2 * HOUR));
	const runbooks: Db['runbooks'] = [
		draft,
		book(
			'photos-db',
			'The Photos database',
			'# The Photos database\n\nPostgres 17 in the `photos-db` container on atlas. Its data is on `tank/apps/photos-db`, which has a quota.\n\n## If it keeps restarting\n\n1. Read its log. *No space left on device* means the quota, not the pool.\n2. Raise the quota. Never delete snapshots without asking.\n3. It recovers by itself within a minute of getting room.\n\n## Who to ask\n\nPriya set it up.',
			['photos'],
			['photos-*']
		),
		book('mail', 'Mail', "Don't restart anything here. Queued mail is safe for five days, so there is time to ask.", ['mail']),
		book(
			'backups',
			'Backups',
			'They run at 02:30 and take about two hours. `script_rerun-backup` on atlas starts one by hand.',
			['backups'],
			['Nightly backup*']
		),
		book(
			'internet',
			'The way out',
			'Everything leaves through the `gateway` container on atlas. If the router itself is off, look at the breaker first.',
			['internet']
		),
		book(
			'power',
			'Power and the server cupboard',
			'The breaker for the cupboard is the third from the left. The spare power supply is on the shelf above.',
			['atlas', 'juno']
		)
	];
	const changes: Db['changes'] = [
		['deploy', 'photos 2.31.0', 'ci', ['photos'], 11 * DAY],
		['deploy', 'recipes 1.9.2', 'ci', ['recipes'], 26 * HOUR],
		['config', 'Keep hourly snapshots for 14 days', 'Priya Raman', ['atlas', 'backups'], 14 * DAY],
		['deploy', 'home-automation 2026.12.1', 'ci', ['home-automation'], 4 * DAY]
	].map(([kind, title, author, about, ago], i) => ({
		id: `chg_${i + 1}`,
		kind: kind as string,
		title: title as string,
		body: '',
		url: kind === 'deploy' ? `https://git.harbourlane.example/home/deploys/${410 + i}` : '',
		author: author as string,
		components: about as string[],
		occurredAt: at(ago as number),
		createdAt: at(ago as number)
	}));
	changes.sort((a, b) => b.occurredAt.localeCompare(a.occurredAt));

	// Settings and the rest ---------------------------------------------------

	const audit: Db['audit'] = (
		[
			['policy.replace', 'policy', 'rules', 'usr_priya', 30 * DAY, { rules: 7 }],
			['user.update', 'user', 'usr_sam', 'usr_priya', 28 * DAY, { disabled: true }],
			['secret.put', 'secret', 'storage_token', 'usr_priya', 50 * DAY, {}],
			['maintenance.create', 'maintenance', 'mnt_vega', 'usr_priya', 2 * DAY, {}],
			['maintenance.create', 'maintenance', 'mnt_printer', 'usr_tom', DAY, {}],
			['rota.override', 'rota', 'rot_primary', 'usr_priya', DAY, { user: 'Priya Raman' }],
			['runner.token', 'runner_token', 'rtk_1', 'usr_priya', 12 * MIN, {}]
		] as const
	)
		.toSorted((a, b) => a[4] - b[4])
		.map(([action, objectKind, objectId, by, ago, data], i, all) => ({
			seq: all.length - i,
			id: `aud_${all.length - i}`,
			actor: user(by),
			action,
			objectKind,
			objectId,
			objectName: '',
			data,
			createdAt: at(ago)
		}));

	const db: Db = {
		setupNeeded: false,
		configProblem: '',
		users,
		passkeys: [
			passkey('usr_priya', 'Chrome on Android', { synced: true, createdAt: at(41 * DAY), lastUsedAt: at(22 * MIN) }),
			passkey('usr_priya', 'Security key', { createdAt: at(40 * DAY) }),
			passkey('usr_priya', 'Safari on Mac', { domain: 'old.harbourlane.example', synced: true, createdAt: at(300 * DAY) }),
			passkey('usr_jonah', 'Safari on iPhone', {
				synced: true,
				createdAt: at(3 * DAY),
				lastUsedAt: at(3 * DAY),
				phoneUsedAt: at(3 * DAY)
			})
		],
		sessions: [
			{
				id: 'ses_1',
				userId: 'usr_priya',
				userAgent: 'Mozilla/5.0 (X11; Linux x86_64; rv:148.0) Gecko/20100101 Firefox/148.0',
				createdAt: at(12 * DAY),
				lastSeenAt: at(MIN),
				expiresAt: soon(30 * DAY),
				current: true
			},
			{
				id: 'ses_2',
				userId: 'usr_priya',
				userAgent:
					'Mozilla/5.0 (iPhone; CPU iPhone OS 20_2 like Mac OS X) AppleWebKit/605.1.15 Version/20.2 Mobile/15E148 Safari/604.1',
				createdAt: at(30 * DAY),
				lastSeenAt: at(9 * HOUR),
				expiresAt: soon(21 * DAY),
				current: false
			}
		],
		tokens: [
			{
				id: 'tok_ci',
				name: 'CI deploys',
				scope: 'changes',
				hint: 'k2M',
				createdBy: 'usr_priya',
				createdAt: at(120 * DAY),
				expiresAt: null,
				lastUsedAt: at(26 * HOUR)
			},
			{
				id: 'tok_agent',
				name: 'Laptop agent',
				scope: 'agent',
				hint: 'Zp9',
				createdBy: 'usr_priya',
				createdAt: at(20 * DAY),
				expiresAt: soon(10 * DAY),
				lastUsedAt: at(12 * DAY - 40 * MIN)
			},
			{
				id: 'tok_wall',
				name: 'Hallway dashboard',
				scope: 'read',
				hint: 'x7c',
				createdBy: 'usr_sam',
				createdAt: at(150 * DAY),
				expiresAt: null,
				lastUsedAt: at(97 * DAY)
			}
		],
		groups,
		components,
		sources,
		checks,
		checkRules,
		alerts,
		monitors,
		monitorRuns: {},
		appProblems: {},
		comparedWith: {},
		incidents,
		checkLinks,
		updates,
		timeline,
		messages,
		toolCalls,
		proposals,
		questions,
		suggestions: [],
		runs,
		pages,
		grants: [],
		maintenance,
		rotas,
		rotaOverrides,
		escalation,
		channels,
		policyRules,
		runners,
		runnerTokens,
		githubApp: {
			id: 24,
			server: 'https://github.com',
			name: 'Firstline demo',
			slug: 'firstline-demo',
			account: 'harbour',
			owner: 'harbour',
			installation: 307,
			managed: false,
			revision: 'demo'
		},
		catalog: {
			revision: 'demo',
			secretStores: [
				{
					name: 'keys',
					kind: 'infisical',
					config: {
						address: 'https://keys.harbourlane.example',
						projectId: '6b1f7c1e-2d53-4c0b-9a40-7f1f6f0f2a11',
						environment: 'prod',
						folder: '/'
					},
					askForKeys: true
				},
				{ name: 'front-door', kind: 'lockers.lockers', config: { address: 'https://lockers.harbourlane.example' } }
			],
			secrets: [
				{
					name: 'storage_token',
					runners: ['atlas'],
					description: 'Read queue and deployment status',
					hosts: ['app.example', 'deploy.example']
				},
				{
					name: 'plugin_heating_token',
					description: 'Entered for the plugin heating.',
					hosts: ['heating.harbourlane.example']
				}
			],
			requests: [
				{
					name: 'queue-length',
					description: 'How many jobs are waiting for a worker?',
					method: 'GET',
					url: 'https://app.example/queue',
					headers: { Authorization: 'Bearer {{secret.storage_token}}' },
					answer: { fields: [{ name: 'Waiting', path: 'queue.waiting' }] },
					class: 'read',
					ask: 'always'
				},
				{
					name: 'deployment-status',
					description: 'Check the latest deployment.',
					method: 'GET',
					url: 'https://deploy.example/latest',
					headers: { Authorization: 'Bearer {{secret.storage_token}}' },
					answer: { fields: [{ name: 'Status', path: 'status' }] },
					class: 'read',
					ask: 'policy'
				},
				{
					name: 'photos-jobs',
					description: 'How far behind are thumbnails and imports in Photos?',
					method: 'GET',
					url: 'http://photos:2283/api/jobs',
					answer: {
						fields: [
							{ name: 'Thumbnails', path: 'thumbnails.waiting' },
							{ name: 'Imports', path: 'imports.waiting' }
						]
					},
					class: 'read',
					ask: 'policy',
					runner: 'atlas'
				},
				{
					name: 'photos-status',
					description: 'What Photos says is wrong with itself.',
					method: 'GET',
					url: 'http://photos:2283/api/status',
					class: 'read',
					ask: 'policy',
					runner: 'atlas'
				},
				{
					name: 'mail-sign-ins',
					description: 'Ask Mail to try its sign-ins.',
					method: 'POST',
					url: 'http://mail:8080/api/sign-ins',
					class: 'operate',
					ask: 'policy'
				},
				{
					name: 'photos-rebuild',
					description: 'Rebuild the Photos library from scratch.',
					method: 'POST',
					url: 'http://photos:2283/api/rebuild',
					class: 'write',
					ask: 'always'
				},
				heating.request
			]
		},
		repositories: [
			{
				id: 'repo_demo',
				name: 'deploy',
				branch: 'main',
				url: 'https://git.harbourlane.example/home/deploy.git',
				description: 'Deployment files for Photos and its database.',
				hidden: [],
				public: false,
				managed: false
			}
		],
		mcpServers,
		runbooks,
		plugins: [
			heating.plugin,
			seedCode(installedCode, at(3 * DAY), [
				{
					...{
						at: at(26 * HOUR),
						version: '1.2.0',
						other: false,
						kind: 'lockers.lockers',
						function: 'list',
						said: 'page 3 of the lockers'
					},
					crash: "TypeError: Cannot read property 'number' of undefined\n\tat list (main.js:14:31)"
				},
				{
					...{ at: at(3 * DAY), version: '1.2.0', other: false, kind: 'lockers.lockers', function: 'check', crash: '' },
					said: 'the service says that it runs 4.2'
				}
			])
		],
		pluginLock: { replicas: 1, without: 0, allowed: false, by: { kind: 'system', id: '' } },
		experience: [2, 1].map((version) => ({
			version,
			at: at(2 * DAY - (45 + version) * MIN),
			by: { kind: 'agent', id: 'rsp_141' },
			reason: '',
			lines: [
				'Restarting the gateway did not restore its missing network.',
				'When the edge network was missing, docker network connect edge gateway restored connectivity.'
			]
				.slice(0, version)
				.map((text) => ({ text, incidentId: 'inc_141', number: 141, added: at(2 * DAY), pinned: false }))
		})),
		attempt: {
			callId: gatewayCall,
			incidentId: 'inc_141',
			number: 141,
			action: 'Restart gateway · approved',
			at: at(2 * DAY - 5 * MIN),
			checks: ['gateway'],
			components: ['internet'],
			outcome: "didn't help",
			reason: 'Checks did not clear within ten minutes.'
		},
		memories,
		memoryLinks: [
			{ fromId: 'mem_1', targetId: 'mem_3', relation: 'contradicts' },
			{ fromId: 'mem_1', targetId: 'inc_142', relation: 'explains' },
			{ fromId: 'mem_1', targetId: 'rbk_photos-db', relation: 'fixed_by' },
			{ fromId: 'mem_4', targetId: 'mem_8', relation: 'supersedes' },
			{ fromId: 'mem_2', targetId: 'mem_4', relation: 'relates_to' }
		],
		changes,
		settings: {
			statusPage: {
				title: 'Harbour Lane',
				description: 'Is it just me, or is it down?',
				logoUrl: '',
				supportUrl: 'mailto:priya@harbourlane.example',
				accentColor: '#d9480f',
				timezone: 'Europe/London',
				historyDays: 90,
				showUptime: true,
				subscriptions: true,
				neverSay: ['Project Osprey'],
				privateMatches: ['harbourlane.example']
			},
			correlation: { graceSeconds: 60, groupSeconds: 300, reopenSeconds: 900, resolveSeconds: 300, unmapped: 'incident' },
			paging: { onOpenSeverity: 'auto', alwaysSeverity: 'critical', unresolvedMinutes: 60, remindMinutes: 30 },
			responder: {
				enabled: true,
				engine: 'claude-code',
				model: 'sonnet',
				mode: 'assist',
				minSeverity: 'minor',
				maxConcurrent: 3,
				web: true,
				maxMinutes: 60,
				maxActions: 20,
				maxCostUsd: 5,
				instructions: 'Prefer fixes that can be undone. Nobody minds if Films is down overnight.'
			},
			publish: {
				targets: [
					{
						id: 'pub_s3',
						kind: 's3',
						endpoint: 'https://s3.eu-west-2.example',
						region: 'eu-west-2',
						bucket: 'harbourlane-status',
						secretName: 's3_status',
						enabled: true
					}
				]
			},
			retention: { alertDays: 90, outputDays: 90 },
			managed: {}
		},
		secrets: ['anthropic_api_key', 'plugin_heating_token', 's3_status', 'storage_token'],
		publishStatus: [{ targetId: 'pub_s3', lastSuccess: at(7 * MIN), lastAttempt: at(7 * MIN), lastError: '' }],
		subscriptions: [
			{
				id: 'sub_1',
				kind: 'email',
				target: 'mette@harbourlane.example',
				components: [],
				internal: false,
				confirmedAt: at(90 * DAY),
				createdAt: at(90 * DAY)
			},
			{
				id: 'sub_2',
				kind: 'email',
				target: 'grandad@example.net',
				components: ['cmp_photos'],
				internal: false,
				confirmedAt: null,
				createdAt: at(3 * DAY)
			},
			{
				id: 'sub_3',
				kind: 'webhook',
				target: 'https://chat.harbourlane.example/hooks/incidents',
				components: [],
				internal: true,
				confirmedAt: at(60 * DAY),
				createdAt: at(60 * DAY)
			}
		],
		audit,
		responder: {
			ready: true,
			running: 1,
			engines: [
				{
					name: 'claude-code',
					title: 'Claude Code',
					installed: true,
					installing: false,
					version: '2.1.353',
					signedIn: true,
					signInMethod: 'api_key',
					loginCommandHint: 'docker exec -it <container> firstline claude login',
					models: ['haiku', 'sonnet', 'opus']
				},
				{
					name: 'anthropic',
					title: 'Anthropic API',
					installed: true,
					installing: false,
					signedIn: true,
					signInMethod: 'api_key',
					models: ['haiku', 'sonnet', 'opus']
				}
			]
		}
	};
	addConfig(db, now);
	return db;
}
