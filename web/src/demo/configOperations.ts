import { glob } from '../lib/glob.ts';
import { forbiddenPhrase } from '../lib/room/public.ts';
import { reach } from '../lib/config/graph.ts';
import { outcomeOf } from '../lib/config/rules.ts';
import { whyNotFrom } from '../lib/requests/runners.ts';
import type { Check, Component, Maintenance, Monitor, MonitorBody, MonitorConfig, MonitorRun, Source, User } from './db.ts';
import type { PingKey } from '../lib/api/index.ts';
import { free, pause, refuse, secret } from './helpers.ts';
import { configText, historyOf, lookedAt, proposalsFrom, triedAnswers } from './monitors.ts';
import type { Handlers } from './operations.ts';
import { uptimeOf } from './uptime.ts';
import { Refusal, type World } from './world.ts';

type Mine =
	| 'listComponents'
	| 'createComponent'
	| 'editExperience'
	| 'acceptExperience'
	| 'getComponent'
	| 'updateComponent'
	| 'deleteComponent'
	| 'overrideComponent'
	| 'listGroups'
	| 'createGroup'
	| 'updateGroup'
	| 'deleteGroup'
	| 'listSources'
	| 'createSource'
	| 'updateSource'
	| 'rotateSource'
	| 'deleteSource'
	| 'listChecks'
	| 'updateChecks'
	| 'deleteCheck'
	| 'listAlerts'
	| 'listCheckRules'
	| 'replaceCheckRules'
	| 'listMonitors'
	| 'createMonitor'
	| 'updateMonitor'
	| 'rotateMonitor'
	| 'getMonitorHistory'
	| 'getMonitorProblems'
	| 'tryMonitor'
	| 'previewImport'
	| 'previewImportFile'
	| 'importMonitors'
	| 'listComparisons'
	| 'useMonitors'
	| 'getMonitorConfig'
	| 'getPingKey'
	| 'setPingKey'
	| 'runMonitor'
	| 'deleteMonitor'
	| 'listChanges'
	| 'recordChange'
	| 'listMaintenance'
	| 'scheduleMaintenance'
	| 'getMaintenance'
	| 'updateMaintenance'
	| 'startMaintenance'
	| 'completeMaintenance'
	| 'cancelMaintenance'
	| 'postMaintenanceUpdate'
	| 'listRunbooks'
	| 'createRunbook'
	| 'updateRunbook'
	| 'deleteRunbook';

const ADDRESS = 'https://firstline.harbourlane.example';
const FIRST_SIGNAL_MS = 7_000;

/**
 * Components, signals, maintenance and runbooks. They follow the server's own rules closely enough
 * that what a form gets back here is what it would get there.
 */
export function configOperations(world: World): Pick<Handlers, Mine> {
	const me = (user: User) => ({ kind: 'user' as const, id: user.id });
	const stamp = () => ({ createdAt: world.now(), updatedAt: world.now() });
	const slugFor = (list: { id: string; slug: string }[], slug: string, except?: string) => {
		if (!/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(slug)) throw refuse('slug', 'use lowercase letters, numbers and single dashes');
		return free(list, slug, except);
	};
	const changed = (user: User, action: string, kind: string, id: string, event = true) => {
		world.audit(me(user), action, kind, id);
		if (!event) return;
		const type = kind === 'component' || kind === 'group' ? 'components.changed' : 'settings.changed';
		world.publish(type, null, id, { kind });
	};

	// Components ----------------------------------------------------------------

	/** Nobody may put a word on the status page that must never go public. */
	const publicName = (field: string, text: string) => {
		const word = forbiddenPhrase(text, world.db.settings.statusPage.neverSay);
		if (word) throw refuse(field, `the status page would show "${word}", which must never go public`);
	};
	const checkPublic = (body: { name: string; description?: string; groupId?: string; public?: boolean }) => {
		if (!body.public) return;
		publicName('name', body.name);
		publicName('description', body.description ?? '');
		if (body.groupId) publicName('groupId', world.find(world.db.groups, body.groupId).name);
	};
	const blankComponent = {
		...{ description: '', dependsOn: [] as string[], groupId: null, runnerId: null, escalationPolicyId: null, position: 0 },
		...{ public: false, critical: false, alwaysPage: false }
	};

	const checkNeeds = (id: string, dependsOn: string[]) => {
		const proposed = world.db.components.map((c) => (c.id === id ? { ...c, dependsOn } : c));
		const circle = dependsOn.includes(id) || dependsOn.some((need) => reach(proposed, need, 'needs').some((c) => c.id === id));
		if (circle) throw refuse('dependsOn', 'would make it depend on itself');
	};

	// Signals -------------------------------------------------------------------

	const newCheck = (values: Pick<Check, 'sourceId' | 'externalKey' | 'name'> & Partial<Check>): Check => {
		const now = world.now();
		const check: Check = {
			id: world.id('chk'),
			componentId: null,
			impact: null,
			reportedImpact: 'outage',
			configured: false,
			graceSeconds: null,
			muted: false,
			state: 'unknown',
			stateSince: now,
			badSince: null,
			summary: '',
			labels: {},
			url: '',
			incidentId: null,
			lastIncidentId: null,
			suppressedBy: null,
			suppressedUntil: null,
			managed: false,
			lastSeenAt: now,
			createdAt: now,
			...values
		};
		if (!check.configured) Object.assign(check, outcomeOf(world.db.checkRules, check));
		world.db.checks.push(check);
		return check;
	};
	const editableSource = (id: string): Source => {
		if (id === 'src_builtin') throw new Refusal(403, 'not allowed');
		return world.editable(world.db.sources, id);
	};
	const checkMapping = (source: Pick<Source, 'kind' | 'config'>) => {
		if (source.kind !== 'webhook') return;
		const { firing = ['firing'], ok = ['ok'], key = 'key', state = 'status' } = (source.config ?? {}) as Record<string, unknown>;
		const lists = [firing, ok] as string[][];
		if (!key || !state || lists.some((list) => !list.length))
			throw refuse('config', 'key, state, firing and ok must not be empty');
		const lower = lists.map((list) => list.map((word) => word.toLowerCase()));
		if (lower[0]!.some((word) => lower[1]!.includes(word))) throw refuse('config', 'a state cannot mean both firing and ok');
	};
	/** Someone presses the test button in the other tool, a few seconds after the address was made. */
	const hearFrom = (sourceId: string) => {
		const timer = setTimeout(() => {
			const source = world.db.sources.find((s) => s.id === sourceId);
			if (!source?.enabled || source.lastSeenAt) return;
			world.patch(world.db.sources, sourceId, { lastSeenAt: world.now() });
			const check = newCheck({
				sourceId,
				externalKey: 'first',
				name: source.kind === 'netdata' ? 'test_alarm' : 'Guest wifi',
				state: 'ok',
				summary: 'OK'
			});
			world.publish('check.changed', null, check.id);
		}, FIRST_SIGNAL_MS);
		timer.unref?.();
	};

	let pingKey: PingKey = { hint: '', createdAt: null, managed: false };

	const pausedRequest = (name: string) =>
		world.db.plugins.some(
			(p) => !p.enabled && Object.entries(p.copies).some(([key, copy]) => key.startsWith('request/') && copy.itemId === name)
		);
	const paused = 'the plugin that brought its request is switched off';
	/** Why an app report can't use the request it names, as the server says it. */
	const usableRequest = (name: string): string => {
		const request = world.db.catalog.requests.find((r) => r.name === name);
		if (!request) return `there's no request called ${name}`;
		if (request.class === 'write') return `the request ${name} has the class write, and a monitor only reads`;
		if (Object.keys(request.args ?? {}).length) return `the request ${name} has arguments, and a monitor can't fill them in`;
		return '';
	};

	const checkMonitor = (
		m: {
			name?: string;
			kind: string;
			config: MonitorConfig;
			intervalSeconds?: number;
			slug?: string;
			runnerId?: string;
			timeoutSeconds?: number;
			failuresToFire?: number;
		},
		id?: string,
		needName = true
	) => {
		const { config } = m;
		const others = world.db.monitors.filter((other) => other.id !== id);
		// A try names no monitor of its own, so no name is in use yet: the server looks at no names then.
		if (needName && others.some((other) => other.name === (m.name ?? '').trim()))
			throw refuse('name', 'is already used by another monitor');
		if (needName && m.slug && others.some((other) => other.slug === m.slug))
			throw refuse('slug', 'is already used by another monitor');
		if (config.schedule !== undefined && !/^(@\w+|(\S+\s+){4}\S+)$/.test(config.schedule.trim()))
			throw refuse('config.schedule', 'has to be five fields, such as 0 3 * * *');
		if (m.kind === 'app') {
			const interval = m.intervalSeconds ?? 0;
			if (interval < 300 || interval > 2_678_400) throw refuse('intervalSeconds', 'must be between 300 and 2678400');
		} else if (!config.schedule && !((m.intervalSeconds ?? 0) >= 10))
			throw refuse('intervalSeconds', 'must be at least 10 seconds');
		const address = (text = '') => /^[^\s:]+:\d{1,5}$/.test(text);
		if (needName && !(m.name ?? '').trim()) throw refuse('name', 'is required');
		if (m.kind === 'http') {
			const url = URL.canParse(config.url ?? '') ? new URL(config.url!) : undefined;
			if (!url || !/^https?:$/.test(url.protocol) || url.username)
				throw refuse('config.url', 'expected an HTTP or HTTPS URL without credentials');
			if (config.certDaysLeft && url.protocol !== 'https:')
				throw refuse('config.certDaysLeft', 'use a positive number of days with HTTPS');
			if (config.expectStatus?.some((s) => !/^[1-5]\d\d(-[1-5]\d\d)?$/.test(s)))
				throw refuse('config.expectStatus', 'expected a status code or range such as 200-299');
		}
		if (m.kind === 'tcp' && !address(config.address)) throw refuse('config.address', 'expected a host and port');
		if (m.kind === 'dns' && !config.hostname?.trim()) throw refuse('config.hostname', 'is required');
		if (m.kind === 'dns' && m.runnerId && !config.resolver)
			throw refuse('config.resolver', 'a check from a runner has to name its resolver');
		if (m.kind === 'ping' && !/^[^\s/]+$/.test(config.hostname ?? ''))
			throw refuse('config.hostname', 'expected a name or an address without a port');
		if (m.kind === 'app') {
			const request = config.request ?? '';
			if (!request) throw refuse('config.request', 'is required');
			if (request.length > 100 || !/^[a-z0-9]+(-[a-z0-9]+)*$/.test(request))
				throw refuse('config.request', 'use up to 100 small letters, numbers and single dashes between them');
			const read = config.read;
			if (!read) throw refuse('config.read.text', 'is required');
			if (!read.text?.length) throw refuse('config.read.text', 'is required');
			// A path is names joined by dots, so an empty name would sit between two dots or at an end.
			for (const [field, paths] of [
				['list', [read.list ?? '']],
				['link', [read.link ?? '']],
				['id', read.id ?? []],
				['text', read.text],
				['only', Object.keys(read.only ?? {})],
				['except', Object.keys(read.except ?? {})]
			] as [string, string[]][]) {
				for (const path of paths) {
					if (path.length > 200) throw refuse(`config.read.${field}`, 'a path is at most 200 characters');
					if (!path && field !== 'list' && field !== 'link') throw refuse(`config.read.${field}`, `the ${field} path is empty`);
					if (path && path.split('.').some((name) => !name))
						throw refuse(`config.read.${field}`, `the path "${path}" has an empty name`);
				}
			}
			for (const filter of ['only', 'except'] as const) {
				const at = `config.read.${filter}`;
				for (const [field, values] of Object.entries(read[filter] ?? {})) {
					if (!values.length) throw refuse(at, `the ${filter} field "${field}" has no values`);
					if (values.length > 50) throw refuse(at, `at most 50 values for one ${filter} field`);
					if (values.some((value) => value.length > 200)) throw refuse(at, 'a value is at most 200 characters');
				}
				if (Object.keys(read[filter] ?? {}).length > 20) throw refuse(at, `at most 20 fields in ${filter}`);
			}
			if ((read.id?.length ?? 0) > 20) throw refuse('config.read.id', 'at most 20 fields in id');
			if (read.text.length > 20) throw refuse('config.read.text', 'at most 20 fields in text');
			if ((config.help ?? '').length > 2000) throw refuse('config.help', 'at most 2000 characters');
			if (config.expectStatus?.some((s) => !/^[1-5]\d\d(-[1-5]\d\d)?$/.test(s)))
				throw refuse('config.expectStatus', 'expected a status code or range such as 200-299');
			const timeout = m.timeoutSeconds ?? 10;
			if (timeout < 1 || timeout > 300) throw refuse('timeoutSeconds', 'must be between 1 and 300');
			const why = usableRequest(request);
			if (why) throw refuse('config.request', why);
		}
	};

	/** Adds a monitor and the check that goes with it. The extra settings are the check's, apart from the two for an import. */
	const addMonitor = (
		body: Omit<MonitorBody, 'check' | 'timeoutSeconds'> & { timeoutSeconds?: number },
		{ comparing = false, address, ...placed }: Partial<Check> & { comparing?: boolean; address?: string } = {}
	) => {
		const heartbeat = body.kind === 'heartbeat';
		const id = world.id('mon');
		const on = body.enabled ?? true;
		const looked = on && !heartbeat;
		const check = newCheck({
			...{ sourceId: 'src_builtin', externalKey: id, name: body.name, ...placed },
			...(looked && { state: 'ok' as const, summary: 'OK' })
		});
		const value = address ?? secret('flhb');
		const { runnerId, timeoutSeconds = 10, ...settings } = body;
		const interval = body.intervalSeconds ?? 0;
		const monitor: Monitor = {
			...{
				failuresToFire: heartbeat ? 1 : 2,
				slug: '',
				runnerId: runnerId || null,
				intervalSeconds: 0,
				timeoutSeconds,
				...settings,
				enabled: on
			},
			...{ id, checkId: check.id, failures: 0, managed: false, comparing, tokenHint: heartbeat ? `…${value.slice(-4)}` : '' },
			...{ lastRunAt: looked ? world.now() : null, lastOkAt: looked ? world.now() : null, lastError: '' },
			lastLatencyMs: looked ? 18 : null,
			nextRunAt: new Date(Date.now() + ((interval || 86_400) + (body.config.heartbeatGraceSeconds ?? 0)) * 1000).toISOString(),
			cutOffAt: null,
			uncheckedSince: null,
			...stamp()
		};
		world.db.monitors.push(monitor);
		world.publish('check.changed', null, check.id);
		return heartbeat ? { monitor, url: `${ADDRESS}/${address ? 'ping' : 'hb'}/${value}` } : { monitor };
	};
	/** The job calls its new address a few seconds later, and once more when it's done. */
	const reportFrom = (id: string) => {
		const say = (delay: number, run: Partial<MonitorRun> & { state: MonitorRun['state'] }) => {
			const timer = setTimeout(() => {
				const monitor = world.db.monitors.find((m) => m.id === id);
				if (!monitor?.enabled) return;
				const [open] = world.db.monitorRuns[id] ?? [];
				const now = world.now();
				world.db.monitorRuns[id] = [
					{ startedAt: open?.startedAt ?? now, endedAt: run.state === 'running' ? null : now, exitCode: null, ...run, id: 1 }
				];
				world.patch(world.db.monitors, id, { lastRunAt: now, ...(run.state === 'ok' && { lastOkAt: now }) });
				if (run.state === 'ok') world.setCheck(monitor.checkId, 'ok', 'OK');
				else world.publish('check.changed', null, monitor.checkId);
			}, delay);
			timer.unref?.();
		};
		say(FIRST_SIGNAL_MS, { state: 'running' });
		say(FIRST_SIGNAL_MS + 5_000, { state: 'ok', exitCode: 0, output: 'Copied 214 files, 1.3 GB' });
	};

	// Maintenance ---------------------------------------------------------------

	const { system } = world;
	const say = (window: Maintenance, body: string, actor: (typeof world.db.updates)[number]['actor'] = system) => {
		const update = {
			id: world.id('upd'),
			incidentId: null,
			maintenanceId: window.id,
			status: window.status,
			body,
			actor,
			createdAt: world.now(),
			editedAt: null
		};
		world.db.updates.push(update);
		world.publish('update.posted', null, update.id, { maintenanceId: window.id });
		return update;
	};
	const move = (id: string, from: Maintenance['status'], to: Maintenance['status'], times: Partial<Maintenance> = {}) => {
		const window = world.find(world.db.maintenance, id);
		if (window.status !== from) throw new Refusal(409, `maintenance is ${window.status}`);
		const now = world.now();
		if (to === 'active' && (times.endsAt ?? window.endsAt) <= now) throw new Refusal(409, 'the end time has passed');
		const next = world.patch(world.db.maintenance, id, {
			...times,
			status: to,
			...(to === 'active' ? { startedAt: now } : { completedAt: now })
		});
		world.publish('maintenance.changed', null, id, { status: to });
		if (to === 'completed') {
			for (const check of world.db.checks.filter((c) => c.suppressedBy === id)) {
				world.patch(world.db.checks, check.id, { suppressedBy: null, suppressedUntil: now });
				world.setCheck(check.id, 'ok', 'OK');
			}
		}
		if (next.public && to === 'active') say(next, 'Maintenance has started.');
		if (next.public && to === 'completed') say(next, 'Maintenance is complete.');
		world.recompute();
		return next;
	};
	/** Nobody may write a word that must never go public, people included. */
	const sayable = (field: string, text = '') => {
		const word = forbiddenPhrase(text, world.db.settings.statusPage.neverSay);
		if (word) throw refuse(field, `it contains "${word}", which must never go public`);
	};
	const checkWindow = (body: { title: string; description?: string; public?: boolean; startsAt: string; endsAt: string }) => {
		if (!body.title.trim()) throw refuse('title', 'is required');
		if (body.public) {
			sayable('title', body.title);
			sayable('description', body.description);
		}
		const ends = Date.parse(body.endsAt);
		if (ends <= Date.parse(body.startsAt) || ends <= Date.now())
			throw refuse('endsAt', 'must be in the future and after the start');
	};
	/** What the server does by itself when a time comes. Here it's caught up with whenever someone looks. */
	const settle = () => {
		for (const { id, status, startsAt, endsAt } of world.db.maintenance) {
			if (status === 'scheduled' && startsAt <= world.now() && endsAt > world.now()) move(id, 'scheduled', 'active');
			if (status === 'active' && endsAt <= world.now()) move(id, 'active', 'completed');
		}
	};

	return {
		listComponents: () => world.db.components.toSorted((a, b) => a.position - b.position || a.name.localeCompare(b.name)),
		createComponent: ({ body, user }) => {
			checkPublic(body);
			const made: Component = {
				...blankComponent,
				...body,
				id: world.id('cmp'),
				slug: slugFor(world.db.components, body.slug),
				status: 'operational' as const,
				statusSince: world.now(),
				overrideStatus: null,
				overrideReason: '',
				managed: false,
				...stamp()
			};
			world.db.components.push(made);
			changed(user, 'component.save', 'component', made.id);
			return made;
		},
		editExperience: ({ path, body, user }) => {
			if (path.id !== 'cmp_internet') throw new Refusal(404, 'No experience for this component.');
			const old = world.db.experience[0]!;
			if (body.version !== old.version) throw new Refusal(409, 'Read the latest version before editing.');
			const lines = body.lines.map(({ was, text, pinned }, i) => {
				const line = old.lines.find((l) => l.text === was);
				if (!line) throw refuse(`lines[${i}].was`, "isn't a line of this version");
				if (!text.trim() || text.includes('\n')) throw refuse(`lines[${i}].text`, 'write one line');
				return { ...line, text: text.trim(), pinned };
			});
			if (old.lines.some((l) => !lines.some((kept) => kept.text === l.text)) && !body.reason?.trim())
				throw refuse('reason', 'explain the change');
			const next = {
				version: old.version + 1,
				by: { kind: 'user' as const, id: user.id },
				at: world.now(),
				reason: body.reason?.trim() || old.reason,
				lines
			};
			world.db.experience.unshift(next);
			changed(user, 'experience.update', 'component', path.id);
			return next;
		},
		acceptExperience: ({ path, body, user }) => {
			const lines = path.id === 'cmp_internet' ? world.db.experience[0]!.lines : [];
			if (!lines.some((l) => l.text === body.line))
				throw new Refusal(409, "The responder's runbook changed, and no longer has this line.");
			world.editable(world.db.runbooks, body.runbookId);
			const runbook = world.find(world.db.runbooks, body.runbookId);
			if (runbook.body.includes(body.line)) return runbook;
			const next = world.patch(world.db.runbooks, runbook.id, { body: `${runbook.body}\n\n${body.line}`.trim() });
			changed(user, 'runbook.save', 'runbook', runbook.id);
			return next;
		},
		getComponent: ({ path }) => {
			const component = world.find(world.db.components, path.id);
			const checks = world.db.checks.filter((c) => c.componentId === component.id);
			return {
				component,
				checks,
				incidents: world.db.incidents.filter((i) => i.components.some((c) => c.componentId === component.id)).slice(0, 20),
				experience: component.slug === 'internet' ? world.db.experience : [],
				runbooks: world.db.runbooks.filter(
					(r) => r.components.includes(component.slug) || r.checks.some((pattern) => checks.some((c) => glob(pattern, c.name)))
				),
				uptime: uptimeOf(world.db, component, 90, Date.now())
			};
		},
		updateComponent: ({ path, body, user }) => {
			world.editable(world.db.components, path.id);
			slugFor(world.db.components, body.slug, path.id);
			checkNeeds(path.id, body.dependsOn ?? []);
			checkPublic(body);
			world.patch(world.db.components, path.id, { ...blankComponent, ...body });
			changed(user, 'component.save', 'component', path.id);
			world.recompute();
			return world.find(world.db.components, path.id);
		},
		deleteComponent: ({ path, user }) => {
			world.editable(world.db.components, path.id);
			world.remove(world.db.components, path.id);
			const { db } = world;
			db.components = db.components.map((c) => ({ ...c, dependsOn: c.dependsOn.filter((id) => id !== path.id) }));
			db.checks = db.checks.map((c) => (c.componentId === path.id ? { ...c, componentId: null } : c));
			db.checkRules = db.checkRules.filter((r) => r.componentId !== path.id);
			db.incidents = db.incidents.map((i) => ({ ...i, components: i.components.filter((c) => c.componentId !== path.id) }));
			db.maintenance = db.maintenance.map((m) => ({ ...m, componentIds: m.componentIds.filter((id) => id !== path.id) }));
			changed(user, 'component.delete', 'component', path.id);
		},
		overrideComponent: ({ path, body, user }) => {
			world.patch(world.db.components, path.id, {
				overrideStatus: body.status,
				overrideReason: body.status ? (body.reason ?? '') : ''
			});
			changed(user, 'component.override', 'component', path.id);
			world.recompute();
			return world.find(world.db.components, path.id);
		},
		listGroups: () => world.db.groups.toSorted((a, b) => a.position - b.position || a.name.localeCompare(b.name)),
		createGroup: ({ body, user }) => {
			const made = {
				id: world.id('grp'),
				name: body.name,
				slug: slugFor(world.db.groups, body.slug),
				position: body.position ?? 0,
				collapsed: body.collapsed ?? false,
				managed: false,
				...stamp()
			};
			world.db.groups.push(made);
			changed(user, 'group.save', 'group', made.id);
			return made;
		},
		updateGroup: ({ path, body, user }) => {
			world.editable(world.db.groups, path.id);
			slugFor(world.db.groups, body.slug, path.id);
			const next = world.patch(world.db.groups, path.id, { position: 0, collapsed: false, ...body });
			changed(user, 'group.save', 'group', path.id);
			return next;
		},
		deleteGroup: ({ path, user }) => {
			world.editable(world.db.groups, path.id);
			world.remove(world.db.groups, path.id);
			world.db.components = world.db.components.map((c) => (c.groupId === path.id ? { ...c, groupId: null } : c));
			changed(user, 'group.delete', 'group', path.id);
		},

		listSources: () => world.db.sources,
		createSource: ({ body, user }) => {
			const value = secret('fli');
			const source: Source = {
				id: world.id('src'),
				kind: body.kind,
				name: body.name,
				config: body.config ?? {},
				tokenHint: value.slice(-4),
				enabled: true,
				managed: false,
				lastSeenAt: null,
				...stamp()
			};
			if (!body.name.trim()) throw refuse('name', 'is required');
			checkMapping(source);
			world.db.sources.push(source);
			changed(user, 'source.create', 'source', source.id, false);
			hearFrom(source.id);
			return { source, url: `${ADDRESS}/ingest/${value}` };
		},
		updateSource: ({ path, body, user }) => {
			const source = editableSource(path.id);
			checkMapping({ ...source, ...body });
			const next = world.patch(world.db.sources, path.id, body);
			changed(user, 'source.update', 'source', path.id, false);
			if (source.enabled && !next.enabled) {
				for (const check of world.db.checks.filter((c) => c.sourceId === path.id))
					world.patch(world.db.checks, check.id, { state: 'unknown', stateSince: world.now(), badSince: null });
				world.publish('check.changed');
				world.recompute();
			}
			return next;
		},
		rotateSource: ({ path, user }) => {
			editableSource(path.id);
			const value = secret('fli');
			world.patch(world.db.sources, path.id, { tokenHint: value.slice(-4) });
			changed(user, 'source.rotate', 'source', path.id, false);
			return { url: `${ADDRESS}/ingest/${value}` };
		},
		deleteSource: ({ path, user }) => {
			editableSource(path.id);
			world.remove(world.db.sources, path.id);
			world.db.checks = world.db.checks.filter((c) => c.sourceId !== path.id);
			world.db.checkRules = world.db.checkRules.filter((r) => r.sourceId !== path.id);
			const left = new Set(world.db.checks.map((c) => c.id));
			world.db.checkLinks = world.db.checkLinks.filter((l) => left.has(l.checkId));
			changed(user, 'source.delete', 'source', path.id, false);
			world.publish('check.changed');
			world.recompute();
		},

		listChecks: ({ query }) =>
			world.db.checks
				.filter(
					(c) =>
						(!query.sourceId || c.sourceId === query.sourceId) &&
						(!query.state || c.state === query.state) &&
						(!query.unmapped || !c.componentId)
				)
				.toSorted((a, b) => a.name.localeCompare(b.name)),
		updateChecks: ({ body }) => {
			const { impact, graceSeconds, componentId, muted, name, configured } = body.edit;
			const onlyMutes = [impact, graceSeconds, componentId, name].every((value) => value === undefined);
			for (const id of body.ids) {
				const check = world.find(world.db.checks, id);
				if (check.managed && !onlyMutes) world.editable(world.db.checks, id);
				const next = world.patch(world.db.checks, id, {
					configured: configured ?? true,
					...(name !== undefined && { name }),
					...(muted !== undefined && { muted }),
					...(componentId !== undefined && { componentId: componentId || null }),
					...(impact !== undefined && { impact: impact === 'source' ? null : impact }),
					...(graceSeconds !== undefined && { graceSeconds: graceSeconds < 0 ? null : graceSeconds })
				});
				world.moveCheck(next, check.componentId, next.componentId);
			}
			if (configured === false) world.applyRules();
			else {
				world.publish('check.changed');
				world.recompute();
			}
			return body.ids.map((id) => world.find(world.db.checks, id));
		},
		deleteCheck: ({ path, user }) => {
			const check = world.editable(world.db.checks, path.id);
			if (check.sourceId === 'src_builtin') throw refuse('id', 'this check belongs to a monitor; delete the monitor instead');
			if (check.incidentId) throw refuse('id', "it's part of an open incident; resolve that first");
			world.remove(world.db.checks, path.id);
			world.db.checkLinks = world.db.checkLinks.filter((l) => l.checkId !== path.id);
			changed(user, 'check.delete', 'check', path.id);
			world.recompute();
		},
		listAlerts: ({ path }) => world.db.alerts.filter((a) => a.checkId === path.id).slice(0, 100),

		listCheckRules: () => world.db.checkRules,
		replaceCheckRules: ({ body, user }) => {
			// Rules from files stay first and as they are, whatever is sent. The rest keep their IDs.
			const files = world.db.checkRules.filter((r) => r.managed);
			const known = new Map(world.db.checkRules.map((r) => [r.id, r]));
			const own = (body ?? []).filter((r) => !known.get(r.id ?? '')?.managed);
			const rules = own.map((r) => ({
				id: r.id && known.has(r.id) ? r.id : world.id('rul'),
				position: 0,
				sourceId: r.sourceId ?? null,
				matchName: r.matchName ?? '',
				matchLabels: r.matchLabels ?? {},
				componentId: r.componentId ?? null,
				impact: r.impact ?? null,
				graceSeconds: r.graceSeconds ?? null,
				muted: r.muted ?? false,
				managed: false,
				...stamp()
			}));
			world.db.checkRules = [...files, ...rules].map((r, position) => ({ ...r, position }));
			changed(user, 'checkrules.replace', 'checkrules', '');
			world.applyRules();
			return world.db.checkRules;
		},

		listMonitors: () => world.db.monitors.map((m) => lookedAt(m, Date.now())),
		createMonitor: ({ body, user }) => {
			checkMonitor(body);
			const { check: placed = {}, ...settings } = body;
			const made = addMonitor(settings, { ...placed, configured: Object.keys(placed).length > 0 });
			world.audit(me(user), 'monitor.create', 'monitor', made.monitor.id);
			if (made.url) reportFrom(made.monitor.id);
			return made;
		},
		updateMonitor: ({ path, body, user }) => {
			const monitor = world.editable(world.db.monitors, path.id);
			if (body.kind !== monitor.kind) throw refuse('kind', 'cannot change the monitor type');
			checkMonitor(body, path.id);
			const { check: _, runnerId, ...settings } = body;
			const next = world.patch(world.db.monitors, path.id, {
				...{ enabled: true, intervalSeconds: 0, ...settings },
				...(runnerId !== undefined && { runnerId: runnerId || null })
			});
			world.patch(world.db.checks, monitor.checkId, {
				name: next.name,
				...(!next.enabled && { state: 'unknown', stateSince: world.now() })
			});
			world.audit(me(user), 'monitor.update', 'monitor', path.id);
			world.publish('check.changed', null, monitor.checkId);
			world.recompute();
			return next;
		},
		getMonitorHistory: ({ path, query }) =>
			historyOf(world.db, world.find(world.db.monitors, path.id), query.days ?? 30, Date.now()),
		getMonitorProblems: ({ path }) => {
			const monitor = world.find(world.db.monitors, path.id);
			if (monitor.kind !== 'app') return [];
			// As the store gives them: those that aren't over first, then the latest.
			return (world.db.appProblems[monitor.id] ?? []).toSorted(
				(a, b) =>
					Number(a.overSince !== null) - Number(b.overSince !== null) ||
					Date.parse(b.lastSeenAt) - Date.parse(a.lastSeenAt) ||
					a.key.localeCompare(b.key)
			);
		},
		tryMonitor: async ({ body, user }) => {
			if (body.kind !== 'app') throw refuse('kind', "only an app report can be tried before it's saved");
			checkMonitor(body, undefined, false);
			const name = body.config.request ?? '';
			// As the server does: the try itself is in the audit log, with the request it asked.
			world.audit(me(user), 'monitor.try', 'monitor', world.id('try'), { request: name });
			if (pausedRequest(name)) return { notAsked: paused, latencyMs: 0, report: null };
			const request = world.db.catalog.requests.find((r) => r.name === name)!;
			// A request sent from a runner that's away can't be asked.
			if (request.runner) {
				// template.ts, which names the secrets of a request, imports the UI kit, so the check is here.
				const secrets = /\{\{\s*secret\.[\w.-]+\s*\}\}/.test(JSON.stringify([request.headers, request.body]));
				const why = whyNotFrom(request.runner, request.url, secrets, world.db.runners);
				if (why) {
					await pause(600);
					return { notAsked: why, latencyMs: 0, report: null };
				}
			}
			await pause(600);
			// What asking gives is recorded per request; the demo doesn't read answers itself.
			return triedAnswers[name] ?? { problem: 'it answered HTTP 404', latencyMs: 42, report: null };
		},
		previewImport: async ({ path, body }) => {
			if (path.kind !== 'healthchecks') throw refuse('settings', 'Uptime Kuma needs its file instead');
			if (!body.settings?.['key']) throw refuse('settings.key', 'is required');
			await pause(600);
			return proposalsFrom(world.db, path.kind);
		},
		previewImportFile: async ({ path }) => {
			await pause(600);
			return proposalsFrom(world.db, path.kind);
		},
		importMonitors: ({ body, user }) =>
			(body.monitors ?? []).map((m) => {
				const { key, theirName, address, labels, ...settings } = m;
				const from = proposalsFrom(world.db, body.kind).find((p) => p.theirName === theirName);
				const old = world.db.checks.find((c) => c.sourceId === `src_${body.kind}` && c.externalKey === key);
				const muted = old?.muted ?? false;
				const made = addMonitor(settings, {
					...{ ...from?.check, configured: true, muted: true, ...(labels && { labels }) },
					...(!muted && { comparing: true }),
					...(address && { address })
				});
				if (!muted) world.db.comparedWith[made.monitor.id] = { kind: body.kind, checkId: old?.id };
				world.audit(me(user), 'monitor.import', 'monitor', made.monitor.id);
				return made;
			}),
		listComparisons: () =>
			world.db.monitors
				.filter((m) => m.comparing)
				.map((m) => {
					const { state, stateSince } = world.find(world.db.checks, m.checkId);
					const { kind, checkId } = world.db.comparedWith[m.id]!;
					const old = world.db.checks.find((c) => c.id === checkId);
					const since = old && old.stateSince > stateSince ? old.stateSince : stateSince;
					const differ = old && state !== 'unknown' && old.state !== 'unknown' && old.state !== state;
					return {
						...{ monitorId: m.id, state, since: stateSince, kind, noReport: m.kind === 'heartbeat' && !m.lastRunAt },
						...(old && {
							other: {
								...{ id: old.id, name: old.name, source: world.find(world.db.sources, old.sourceId).name, state: old.state },
								...{ since: old.stateSince, muted: old.muted, inIncident: !!old.incidentId }
							}
						}),
						differSince: differ && Date.now() - Date.parse(since) >= 120_000 ? since : null
					};
				}),
		useMonitors: ({ body, user }) => {
			const done = (body.ids ?? []).map((id) => {
				const { name, comparing, managed, enabled, checkId } = world.find(world.db.monitors, id);
				const says = (used: boolean, note?: string) => ({ id, name, used, ...(note && { note }) });
				if (!comparing) return says(false, "It isn't compared with anything any more.");
				if (managed) return says(false, 'It comes from your config files. Take muted: true out there.');
				const { kind, checkId: oldId } = world.db.comparedWith[id]!;
				const tool = kind === 'kuma' ? 'Uptime Kuma' : 'Healthchecks';
				const old = world.db.checks.find((c) => c.id === oldId);
				if (body.muteOld) {
					const nobody = `so nothing would watch this without ${tool}.`;
					if (!enabled) return says(false, `It's switched off, ${nobody}`);
					if (world.find(world.db.checks, checkId).state === 'unknown')
						return says(false, `Firstline doesn't know yet how it is, ${nobody}`);
					if (old?.incidentId)
						return says(
							false,
							`The check from ${tool} is part of an open incident, and switching it off would look like a recovery.`
						);
					if (old) world.patch(world.db.checks, old.id, { muted: true, configured: true });
				}
				world.patch(world.db.checks, checkId, { muted: false });
				world.patch(world.db.monitors, id, { comparing: false });
				world.audit(me(user), 'monitor.use', 'monitor', id);
				return says(
					true,
					body.muteOld && !old
						? `${tool} hasn't told Firstline about this yet, so there was nothing to mute. Stop it there, or both will alert.`
						: ''
				);
			});
			world.publish('check.changed');
			world.recompute();
			return done;
		},
		getMonitorConfig: ({ query }) => ({ text: configText(world.db, query.id ? [query.id].flat() : undefined) }),
		getPingKey: () => pingKey,
		setPingKey: ({ body, user }) => {
			const key = body.key || secret('flpk');
			pingKey = { hint: `…${key.slice(-4)}`, createdAt: world.now(), managed: false };
			changed(user, 'ping_key.set', 'ping_key', 'ping_key');
			return { key };
		},
		rotateMonitor: ({ path, user }) => {
			if (world.editable(world.db.monitors, path.id).kind !== 'heartbeat')
				throw refuse('kind', 'only heartbeats have a ping URL');
			const value = secret('flhb');
			world.patch(world.db.monitors, path.id, { tokenHint: `…${value.slice(-4)}` });
			world.audit(me(user), 'monitor.rotate', 'monitor', path.id);
			return { url: `${ADDRESS}/hb/${value}` };
		},
		runMonitor: async ({ path }) => {
			const { kind, enabled, uncheckedSince, config, checkId } = world.find(world.db.monitors, path.id);
			if (kind === 'heartbeat') throw refuse('kind', 'a heartbeat waits for pings and has nothing to run');
			if (!enabled) throw new Refusal(409, 'this monitor is turned off');
			await pause(700);
			if (world.db.monitors.find((m) => m.id === path.id)?.runnerId === 'run_vega')
				throw new Refusal(409, "vega isn't connected, so nothing checks this");
			if (kind === 'app' && pausedRequest(config.request ?? '')) {
				world.setCheck(checkId, 'unknown', paused);
				return world.patch(world.db.monitors, path.id, { lastError: paused });
			}
			if (uncheckedSince) return world.find(world.db.monitors, path.id); // still nobody can look
			const monitor = world.patch(world.db.monitors, path.id, {
				lastRunAt: world.now(),
				lastOkAt: world.now(),
				lastError: '',
				failures: 0,
				lastLatencyMs: 12 + Math.round(Math.random() * 20)
			});
			world.setCheck(monitor.checkId, 'ok', 'OK');
			return monitor;
		},
		deleteMonitor: ({ path, user }) => {
			const monitor = world.editable(world.db.monitors, path.id);
			world.remove(world.db.monitors, path.id);
			world.db.checks = world.db.checks.filter((c) => c.id !== monitor.checkId && !c.externalKey.startsWith(`${path.id}:`));
			world.audit(me(user), 'monitor.delete', 'monitor', path.id);
			world.publish('check.changed', null, monitor.checkId);
			world.recompute();
		},

		listChanges: () => world.db.changes.toSorted((a, b) => b.occurredAt.localeCompare(a.occurredAt)),
		recordChange: ({ body, user }) => {
			if (user.role === 'viewer') throw new Refusal(403, 'not allowed');
			const change = {
				...{ author: '', body: '', url: '', components: [] },
				...body,
				occurredAt: body.occurredAt ?? world.now(),
				id: world.id('chg'),
				createdAt: world.now()
			};
			world.db.changes.unshift(change);
			return change;
		},

		listMaintenance: () => {
			settle();
			return world.db.maintenance.toSorted((a, b) => b.startsAt.localeCompare(a.startsAt)).slice(0, 100);
		},
		scheduleMaintenance: ({ body, user }) => {
			checkWindow(body);
			const made: Maintenance = {
				id: world.id('mnt'),
				title: body.title,
				description: body.description ?? '',
				status: 'scheduled',
				public: body.public ?? false,
				componentIds: body.componentIds.toSorted(),
				startsAt: body.startsAt,
				endsAt: body.endsAt,
				startedAt: null,
				completedAt: null,
				createdBy: user.id,
				...stamp()
			};
			world.db.maintenance.push(made);
			world.audit(me(user), 'maintenance.schedule', 'maintenance', made.id);
			if (Date.parse(made.startsAt) <= Date.now()) return move(made.id, 'scheduled', 'active');
			world.publish('maintenance.changed', null, made.id);
			return made;
		},
		getMaintenance: ({ path }) => {
			settle();
			return {
				maintenance: world.find(world.db.maintenance, path.id),
				updates: world.db.updates.filter((u) => u.maintenanceId === path.id)
			};
		},
		updateMaintenance: ({ path, body, user }) => {
			const old = world.find(world.db.maintenance, path.id);
			const sameInstant = Date.parse(old.startsAt) === Date.parse(body.startsAt);
			const fixed =
				sameInstant &&
				old.public === (body.public ?? false) &&
				old.componentIds.toSorted().join() === body.componentIds.toSorted().join();
			if (old.status === 'active' && !fixed)
				throw new Refusal(409, 'only the end time, title and description can change during maintenance');
			if (old.status === 'completed' || old.status === 'cancelled') throw new Refusal(409, 'maintenance has ended');
			checkWindow(body);
			const next = world.patch(world.db.maintenance, path.id, { description: '', public: false, ...body });
			world.audit(me(user), 'maintenance.edit', 'maintenance', path.id);
			if (next.status === 'scheduled' && Date.parse(next.startsAt) <= Date.now()) return move(path.id, 'scheduled', 'active');
			world.publish('maintenance.changed', null, path.id);
			return next;
		},
		startMaintenance: ({ path, body }) => {
			const window = world.find(world.db.maintenance, path.id);
			if (body?.endsAt && Date.parse(body.endsAt) <= Date.now()) throw refuse('endsAt', 'must be in the future');
			const length = Date.parse(window.endsAt) - Date.parse(window.startsAt);
			return move(path.id, 'scheduled', 'active', {
				startsAt: world.now(),
				endsAt: body?.endsAt ?? new Date(Date.now() + length).toISOString()
			});
		},
		completeMaintenance: ({ path }) => move(path.id, 'active', 'completed'),
		cancelMaintenance: ({ path }) => move(path.id, 'scheduled', 'cancelled'),
		postMaintenanceUpdate: ({ path, body, user }) => {
			const window = world.find(world.db.maintenance, path.id);
			if (!window.public) throw new Refusal(409, "it isn't public, and only public incidents and maintenance can have updates");
			sayable('body', body.body);
			return say(window, body.body, me(user));
		},

		listRunbooks: () => world.db.runbooks.toSorted((a, b) => a.title.localeCompare(b.title)),
		createRunbook: ({ body, user }) => {
			const made = {
				...{ components: [], checks: [] },
				...body,
				id: world.id('rbk'),
				slug: slugFor(world.db.runbooks, body.slug),
				draft: false,
				managed: false,
				...stamp()
			};
			world.db.runbooks.push(made);
			changed(user, 'runbook.save', 'runbook', made.id);
			return made;
		},
		updateRunbook: ({ path, body, user }) => {
			const old = world.editable(world.db.runbooks, path.id);
			if (body.updatedAt && body.updatedAt !== old.updatedAt)
				throw new Refusal(409, `${old.title} was saved since you opened it. Open it again, so that what was added isn't lost.`);
			slugFor(world.db.runbooks, body.slug, path.id);
			const next = world.patch(world.db.runbooks, path.id, {
				components: [],
				checks: [],
				...body,
				draft: body.draft ?? old.draft
			});
			changed(user, old.draft && !next.draft ? 'runbook.adopt' : 'runbook.save', 'runbook', path.id);
			return next;
		},
		deleteRunbook: ({ path, user }) => {
			world.editable(world.db.runbooks, path.id);
			world.remove(world.db.runbooks, path.id);
			world.db.memoryLinks = world.db.memoryLinks.filter((l) => l.targetId !== path.id);
			changed(user, 'runbook.delete', 'runbook', path.id);
		}
	};
}
