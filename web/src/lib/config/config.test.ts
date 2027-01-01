import { glob } from '#lib/glob.ts';
import { describe, expect, it } from 'vitest';
import type { Check, CheckRule, Comparison, Component, Maintenance, Monitor, MonitorHour } from '#lib/api/index.ts';
import { bulkEdit, byTrouble, checkEdit, filterChecks, likelyComponent, readFilter, whyIgnored, writeFilter } from './checks.ts';
import { branches, outline, reach } from './graph.ts';
import {
	byComponent,
	each,
	filterMonitors,
	lengthOf,
	monitorBody,
	monitorValues,
	problemCount,
	readMonitorFilter,
	stateOf,
	switched,
	target,
	usualInterval,
	whenItFires,
	type Kind,
	type MonitorRow
} from './monitors.ts';
import { agreement, milliseconds, stepsOf, stepText, together, took, topOf } from './history.ts';
import { lastPosition, moved } from './order.ts';
import {
	afterSaving,
	badPattern,
	emptyRule,
	outcomeOf,
	patternFor,
	previewRules,
	ruleBody,
	ruleSentence,
	type Draft,
	type RuleValues
} from './rules.ts';
import { excerpt, runbookReach, uncovered, withoutTitle } from './runbooks.ts';
import {
	agenda,
	alongside,
	atTime,
	calendar,
	clashes,
	endIfStartedNow,
	firstWeekday,
	progress,
	roughly,
	standing,
	timeRange,
	usualStart
} from './schedule.ts';
import { choices } from './catalog.ts';
import { heartbeatSetup, setupFor, shellQuoted, usualName } from './setup.ts';
import { barDate, dayText, notableDay, percentText, uptimeSummary } from './uptime.ts';
import { exampleMessage, mappingConfig, mappingOf, readMessage, usualMapping } from './webhook.ts';

const check = (name: string, extra: Partial<Check> = {}): Check => ({
	id: `chk_${name}`,
	sourceId: 'src_kuma',
	externalKey: name,
	name,
	componentId: null,
	impact: null,
	reportedImpact: 'outage',
	configured: false,
	graceSeconds: null,
	muted: false,
	state: 'ok',
	stateSince: '2026-12-20T03:00:00Z',
	badSince: null,
	summary: 'OK',
	labels: {},
	url: '',
	incidentId: null,
	lastIncidentId: null,
	suppressedBy: null,
	suppressedUntil: null,
	managed: false,
	lastSeenAt: '2026-12-20T03:00:00Z',
	createdAt: '2026-12-20T03:00:00Z',
	...extra
});
const component = (name: string, dependsOn: string[] = [], extra: Partial<Component> = {}) =>
	({ id: name.toLowerCase(), slug: name.toLowerCase(), name, dependsOn, critical: false, ...extra }) as Component;

describe('rules', () => {
	const rule = (values: Partial<RuleValues>): RuleValues => ({ ...emptyRule, ...values });

	it('the first match decides, and an empty rule matches everything', () => {
		const rules = [rule({ matchName: 'mail*', componentId: 'mail' }), rule({ componentId: 'rest', muted: true })];
		expect(outcomeOf(rules, check('Mail SMTP')).componentId).toBe('mail');
		expect(outcomeOf(rules, check('Films'))).toEqual({ componentId: 'rest', impact: null, graceSeconds: null, muted: true });
	});

	it('a rule from a plugin that is off is passed over', () => {
		const rules = [rule({ matchName: 'mail*', componentId: 'mail', paused: true }), rule({ componentId: 'rest' })];
		expect(outcomeOf(rules, check('Mail SMTP')).componentId).toBe('rest');
	});

	it('every part has to match, and a missing label never does', () => {
		const strict = rule({ sourceId: 'src_kuma', matchName: 'p*', matchLabels: { host: 'at*' } });
		const matches = (c: Check) => outcomeOf([{ ...strict, componentId: 'yes' }], c).componentId === 'yes';
		expect(matches(check('photos', { labels: { host: 'atlas' } }))).toBe(true);
		expect(matches(check('photos', { labels: { host: 'juno' } }))).toBe(false);
		expect(matches(check('photos'))).toBe(false);
		expect(outcomeOf([rule({ matchLabels: { constructor: '*' }, componentId: 'yes' })], check('photos')).componentId).toBeNull();
		expect(matches(check('photos', { labels: { host: 'atlas' }, sourceId: 'src_other' }))).toBe(false);
	});

	it('previews what saving changes, and leaves alone what people set', () => {
		const checks = [
			check('mail smtp'),
			check('mail imap', { componentId: 'mail' }),
			check('mail web', { configured: true, componentId: 'web' }),
			check('films', { componentId: 'films' })
		];
		const preview = previewRules(
			[rule({ matchName: 'mail s*', componentId: 'mail' }), rule({ matchName: 'mail*', componentId: 'mail' })],
			checks
		);
		expect(preview.rules[0]!.takes.map((c) => c.name)).toEqual(['mail smtp']);
		expect(preview.rules[1]!.takes.map((c) => c.name)).toEqual(['mail imap']);
		expect(preview.rules[1]!.beaten).toEqual([{ check: checks[0], by: 0 }]);
		expect(preview.rules[1]!.fixed.map((c) => c.name)).toEqual(['mail web']);
		expect(preview.left.map((c) => c.name)).toEqual(['films']);
		expect(preview.changes.map((c) => [c.check.name, c.before.componentId, c.after.componentId])).toEqual([
			['mail smtp', null, 'mail'],
			['films', 'films', null]
		]);
	});

	it('takes over what was saved, and keeps what was changed while it was', () => {
		const draft = (key: string, matchName: string, id?: string): Draft => ({ key, ...(id && { id }), ...rule({ matchName }) });
		const sent = [draft('a', 'mail*', 'rul_1'), draft('b', 'new '), draft('c', 'gone*')];
		const saved = ['mail*', 'new', 'gone*'].map((matchName, i) => ({ ...rule({ matchName }), id: `rul_${i + 1}` }) as CheckRule);
		const now = [draft('b', 'new '), draft('a', 'post*', 'rul_1'), draft('d', 'later*')];
		expect(afterSaving(now, sent, saved)).toEqual([
			draft('b', 'new', 'rul_2'),
			draft('a', 'post*', 'rul_1'),
			draft('d', 'later*')
		]);
	});

	it('sends only what is set, and keeps a grace of nothing', () => {
		expect(ruleBody(emptyRule)).toEqual({});
		expect(ruleBody(rule({ matchName: 'a*', graceSeconds: 0, muted: true }))).toEqual({
			matchName: 'a*',
			graceSeconds: 0,
			muted: true
		});
	});

	it('reads as a sentence', () => {
		const say = (values: Partial<RuleValues>) =>
			ruleSentence(rule(values), { source: () => 'Kuma', component: () => 'Mail' })
				.map((part) => (part.code ? `[${part.text}]` : part.text))
				.join('');
		expect(say({})).toBe('All checks have no component.');
		expect(say({ sourceId: 's', matchName: 'Mail*', componentId: 'm' })).toBe('Checks from Kuma named [Mail*] belong to Mail.');
		expect(say({ matchLabels: { a: 'x', b: 'y*' }, muted: true, impact: 'none' })).toBe(
			'Checks with [a=x] and [b=y*] have no component and are muted.'
		);
		expect(say({ matchName: 'x', componentId: 'm', impact: 'degraded', graceSeconds: 300 })).toBe(
			'Checks named [x] belong to Mail, always count as degraded and wait 5 minutes before they count.'
		);
		expect(say({ matchName: 'x', componentId: 'm', graceSeconds: 0 })).toBe(
			"Checks named [x] belong to Mail and don't wait before they count."
		);
	});

	it('finds patterns the server would never match', () => {
		expect(badPattern(rule({ matchName: 'a*' }))).toBeUndefined();
		expect(badPattern(rule({ matchLabels: { host: '[' } }))).toEqual({ field: 'matchLabels', pattern: '[' });
	});

	it('suggests a pattern that matches the check it came from', () => {
		for (const name of ['photos-db port', 'HighErrorRate (job=node)', 'up', 'a [b] *c', '[x] y', '']) {
			expect(glob(patternFor(name), name), name).toBe(true);
		}
		expect(patternFor('photos-db port')).toBe('photos-db*');
	});
});

describe('dependencies', () => {
	const all = [
		component('Photos', ['atlas']),
		component('Mail', ['juno', 'dns']),
		component('Door', ['home']),
		component('Home', ['juno']),
		component('Printer'),
		component('atlas'),
		component('juno', ['power']),
		component('dns'),
		component('power')
	];
	const names = (list: Component[]) => list.map((c) => c.name);

	it('follows them both ways, nearest first', () => {
		expect(names(reach(all, 'power', 'breaks'))).toEqual(['juno', 'Mail', 'Home', 'Door']);
		expect(names(reach(all, 'door', 'needs'))).toEqual(['Home', 'juno', 'power']);
		expect(reach(all, 'printer', 'breaks')).toEqual([]);
	});

	it('outlines what takes the most down first, and names what else something needs', () => {
		const { roots, alone } = outline(all, 'breaks');
		expect(roots.map((r) => [r.component.name, r.count])).toEqual([
			['power', 4],
			['atlas', 1],
			['dns', 1]
		]);
		expect(names(alone)).toEqual(['Printer']);
		const mail = roots[0]!.branches[0]!.children.find((b) => b.component.name === 'Mail')!;
		expect(names(mail.also)).toEqual(['dns']);
	});

	it('opens something reachable two ways only once', () => {
		const diamond = [
			component('a'),
			component('b', ['a']),
			component('c', ['a']),
			component('d', ['b', 'c']),
			component('e', ['d'])
		];
		const [b, c] = branches(diamond, 'a', 'breaks');
		expect(b!.children[0]).toMatchObject({ repeated: false, children: [{ component: { name: 'e' } }] });
		expect(c!.children[0]).toMatchObject({ repeated: true, children: [] });
	});

	it('survives circles and names that are gone, and leaves nothing out', () => {
		const odd = [component('a', ['b']), component('b', ['a']), component('c', ['gone'])];
		const { roots, alone } = outline(odd, 'breaks');
		expect(roots.map((r) => r.component.name)).toEqual(['a']);
		expect(names(alone)).toEqual(['c']);
		expect(names(reach(odd, 'a', 'breaks'))).toEqual(['b']);
	});
});

describe('order', () => {
	const list = (...positions: number[]) => positions.map((position, i) => ({ id: 'abcde'[i]!, position }));
	const after = (from: { id: string; position: number }[], id: string, by: -1 | 1) => {
		const writes = moved(from, id, by);
		const next = from.map((item) => ({
			...item,
			position: writes.find((w) => w.item.id === item.id)?.position ?? item.position
		}));
		return {
			writes: writes.length,
			order: next
				.toSorted((a, b) => a.position - b.position)
				.map((i) => i.id)
				.join('')
		};
	};

	it('swaps two places and writes no more than that', () => {
		expect(after(list(0, 4, 7, 9), 'b', 1)).toEqual({ writes: 2, order: 'acbd' });
		expect(after(list(0, 4, 7, 9), 'b', -1)).toEqual({ writes: 2, order: 'bacd' });
	});
	it('spreads out items that share a place', () => {
		expect(after(list(0, 0, 0), 'c', -1).order).toBe('acb');
		expect(after(list(5, 5, 6), 'a', 1).order).toBe('bac');
	});
	it('does nothing at the ends', () => {
		expect(moved(list(0, 1), 'a', -1)).toEqual([]);
		expect(moved(list(0, 1), 'b', 1)).toEqual([]);
		expect(lastPosition([])).toBe(0);
		expect(lastPosition(list(3, 9))).toBe(10);
	});
});

describe('checks', () => {
	const components = [component('Photos'), component('Mail'), component('Home automation'), component('Home'), component('vega')];

	it('guesses the component from words in the name, then from labels', () => {
		const likely = (name: string, labels = {}) => likelyComponent({ name, labels }, components)?.name;
		expect(likely('photos-db port')).toBe('Photos');
		expect(likely('Home automation website')).toBe('Home automation');
		expect(likely('HighErrorRate', { service: 'photos-api' })).toBe('Photos');
		expect(likely('Garage freezer')).toBeUndefined();
		expect(likely('photographs')).toBeUndefined();
		expect(likely('mail for photos')).toBeUndefined(); // It could be either.
	});

	it('filters, and keeps the filter in the address', () => {
		const list = [
			check('Photos', { componentId: 'photos', state: 'firing' }),
			check('Wiki', { muted: true, state: 'firing' }),
			check('Films', { labels: { host: 'atlas' } })
		];
		const names = (query: string) => filterChecks(list, readFilter(new URLSearchParams(query))).map((c) => c.name);
		expect(names('')).toHaveLength(3);
		expect(names('state=firing')).toEqual(['Photos', 'Wiki']);
		expect(names('state=muted')).toEqual(['Wiki']);
		expect(names('component=none&search=atlas fi')).toEqual(['Films']);
		expect(names('state=nonsense')).toHaveLength(3);
		expect(writeFilter(readFilter(new URLSearchParams('source=a&state=ok&search=x y')))).toBe('?search=x+y&state=ok&source=a');
		expect(writeFilter(readFilter(new URLSearchParams()))).toBe('');
		expect(byTrouble([list[2]!, list[1]!, list[0]!]).map((c) => c.name)).toEqual(['Photos', 'Films', 'Wiki']);
	});

	it('says why a firing check does not count', () => {
		expect(whyIgnored(check('a', { muted: true }))).toBe('Muted');
		expect(whyIgnored(check('a', { impact: 'none' }))).toBe('Set to have no impact');
		expect(whyIgnored(check('a', { suppressedBy: 'mnt_1' }))).toBe('In maintenance');
		expect(whyIgnored(check('a', { reportedImpact: 'none', impact: 'outage' }))).toBeUndefined();
	});

	it('sends only what changed in the form of one check', () => {
		const before = { name: 'a', componentId: 'photos', impact: 'source', graceSeconds: 60, muted: false } as const;
		expect(checkEdit(before, before)).toEqual({});
		expect(checkEdit(before, { ...before, muted: true })).toEqual({ muted: true });
		expect(checkEdit(before, { ...before, componentId: null, graceSeconds: null, impact: 'none' })).toEqual({
			componentId: '',
			graceSeconds: -1,
			impact: 'none'
		});
	});

	it('changes only what was chosen on several at once', () => {
		const keep = {
			changeComponent: 'keep',
			componentId: 'photos',
			impact: 'keep',
			grace: 'keep',
			graceSeconds: 60,
			muted: 'keep'
		} as const;
		expect(bulkEdit(keep)).toEqual({});
		expect(bulkEdit({ ...keep, changeComponent: 'set', muted: 'no' })).toEqual({ componentId: 'photos', muted: false });
		expect(bulkEdit({ ...keep, changeComponent: 'none', grace: 'usual', impact: 'source' })).toEqual({
			componentId: '',
			graceSeconds: -1,
			impact: 'source'
		});
	});
});

describe('monitors', () => {
	it('says what was left out when no problem is known, and at least how many otherwise', () => {
		const left = "1 entry wasn't looked at";
		expect([problemCount(0, left), problemCount(1, left), problemCount(3, left), problemCount(1, '')]).toEqual([
			"1 entry wasn't looked at",
			'at least 1 problem',
			'at least 3 problems',
			'1 problem'
		]);
	});

	const values = (kind: Kind) => ({ ...monitorValues(), kind, name: ' Router ' });

	it('sends only what its kind uses', () => {
		const http = values('http');
		Object.assign(http.config, { url: ' https://a.example ', address: 'left:22', certDaysLeft: 14, expectBody: ' ok ' });
		expect(monitorBody(http)).toMatchObject({
			failuresToFire: 2,
			config: { url: 'https://a.example', method: 'GET', certDaysLeft: 14, expectBody: ' ok ' }
		});
		expect(monitorBody(http).config).not.toHaveProperty('address');
		expect(monitorBody(values('heartbeat'))).toMatchObject({
			name: 'Router',
			failuresToFire: 1,
			config: { heartbeatGraceSeconds: 3600 }
		});
		expect(monitorBody(values('tcp'), {})).not.toHaveProperty('check');
		const ping = values('ping');
		Object.assign(ping.config, { hostname: ' nas ', resolver: '9.9.9.9' });
		expect(monitorBody(ping).config).toEqual({ hostname: 'nas' });
	});

	it('keeps the settings that the form does not show', () => {
		const web = { kind: 'http', name: 'x', config: { url: 'https://a.example', method: 'GET', certWarnDays: 0 } } as Monitor;
		expect(monitorBody(monitorValues(web)).config).toEqual(web.config);
		const config = { schedule: '0 3 * * *', timezone: 'Europe/London', heartbeatGraceSeconds: 1800, ignoreUnfinished: true };
		const job = { kind: 'heartbeat', name: 'x', config, intervalSeconds: 0, failuresToFire: 1 } as Monitor;
		expect(monitorBody(monitorValues(job))).toMatchObject({ config, intervalSeconds: 0 });
		expect(target(job)).toBe('A report on the schedule 0 3 * * *, Europe/London');
		expect(whenItFires(monitorValues(job))).toBe(
			"It fires when a run on its schedule is 30 minutes late, or as soon as the job reports a failure. A run that starts and doesn't finish only shows when the next report is missed."
		);
		config.ignoreUnfinished = false;
		expect(whenItFires({ ...monitorValues(job), failuresToFire: 2 })).toBe(
			"It fires when it misses 2 runs of its schedule in a row, or when the job reports 2 failures in a row. A run that starts and doesn't finish within 30 minutes is a failure too."
		);
	});

	it('keeps the statuses an app report expects', () => {
		const config = {
			request: 'status',
			expectStatus: ['200-299', '400'],
			read: { id: ['id'], text: ['message'] },
			help: 'What the app answers'
		};
		const monitor = { kind: 'app', name: 'x', config } as Monitor;
		expect(monitorBody(monitorValues(monitor)).config).toEqual(config);
	});

	it('sends what an app report has, and no runner', () => {
		const app = values('app');
		Object.assign(app.config, { request: ' status ', help: ' Restart it ', expectStatus: ['200-299', '400'] });
		Object.assign(app.config.read, {
			list: ' data.issues ',
			text: ['message'],
			only: { type: ' warning, error ', severity: ' , ', blank: '' },
			except: { 'disks.id': ' @any ', blank: '' },
			id: ['id'],
			link: ' wikiUrl '
		});
		app.runnerId = 'run_juno';
		const body = monitorBody(app);
		expect(body.config).toEqual({
			request: 'status',
			help: 'Restart it',
			expectStatus: ['200-299', '400'],
			read: {
				list: 'data.issues',
				text: ['message'],
				only: { type: ['warning', 'error'] },
				except: { 'disks.id': ['@any'] },
				id: ['id'],
				link: 'wikiUrl'
			}
		});
		expect(body).not.toHaveProperty('runnerId');
		expect(body).not.toHaveProperty('slug');
		expect(body.failuresToFire).toBe(2);
		// The read goes along even when every part of it is empty: the server refuses an app report without one.
		expect(monitorBody(values('app')).config).toEqual({ read: {} });
	});

	it('sends back what an app report was made with', () => {
		const config: Monitor['config'] = {
			request: 'status',
			expectStatus: ['400'],
			read: {
				list: 'data.issues',
				only: { type: ['warning', 'error'] },
				except: { site: ['attic, left', 'shed'] },
				id: ['id'],
				text: ['message'],
				link: 'wikiUrl'
			},
			help: 'What to do'
		};
		const monitor = { kind: 'app', name: 'x', config, intervalSeconds: 600, timeoutSeconds: 300 } as Monitor;
		const body = monitorBody(monitorValues(monitor), undefined, monitor);
		expect(body).toMatchObject({ config, intervalSeconds: 600, timeoutSeconds: 300 });
		expect(body).not.toHaveProperty('runnerId');
	});

	it('sends back an only value with a comma or spaces in it as it was', () => {
		// The server counts values exactly, so an untouched save must not split one with a comma in it
		// or drop one of only spaces.
		const only = { status: ['disk, full'], level: [' '], type: ['warning', 'error'] };
		const config: Monitor['config'] = { request: 'status', read: { text: ['message'], only } };
		const monitor = { kind: 'app', name: 'x', config } as Monitor;
		expect(monitorBody(monitorValues(monitor), undefined, monitor).config).toMatchObject({ read: { only } });
		// A field someone changed goes by what's in the form now, split on commas as before.
		const changed = monitorValues(monitor);
		changed.config.read.only['status'] = 'disk, full, half';
		expect(monitorBody(changed, undefined, monitor).config).toMatchObject({
			read: { only: { status: ['disk', 'full', 'half'], level: [' '], type: ['warning', 'error'] } }
		});
	});

	it('says when an app report fires, in both halves', () => {
		const app = (intervalSeconds: number, failuresToFire: number | null = null) =>
			whenItFires({ ...values('app'), intervalSeconds, failuresToFire });
		expect(app(600)).toBe(
			"It asks every 10 minutes. A problem counts once two answers in a row have it. If the app doesn't answer, it fires after 2 failures in a row, so 10 minutes after the first."
		);
		expect(app(86_400)).toBe(
			"It asks every day. A problem counts at once. If the app doesn't answer, it fires after 2 failures in a row, so 1 day after the first."
		);
		expect(app(600, 1)).toBe(
			"It asks every 10 minutes. A problem counts once two answers in a row have it. If the app doesn't answer, it fires the first time."
		);
		expect(app(3600)).toBe(
			"It asks every hour. A problem counts at once. If the app doesn't answer, it fires after 2 failures in a row, so 1 hour after the first."
		);
		expect(app(3599)).toContain('A problem counts once two answers in a row have it.');
		expect(app(600, 3)).toContain('so 20 minutes after the first.');
	});

	it('starts an app report at ten minutes', () => {
		expect(usualInterval('app')).toBe(600);
	});

	it('goes by a schedule or an interval, and never by both', () => {
		const job = values('heartbeat');
		Object.assign(job.config, { schedule: ' 0 3 * * * ', timezone: 'Europe/London' });
		expect(monitorBody({ ...job, when: 'schedule', slug: ' nightly ' })).toMatchObject({
			...{ intervalSeconds: 0, slug: 'nightly' },
			config: { schedule: '0 3 * * *', timezone: 'Europe/London' }
		});
		const often = monitorBody(job);
		expect(often.intervalSeconds).toBe(86_400);
		expect(often.config).toEqual({ heartbeatGraceSeconds: 3600 });
	});

	it('says out loud what the server would otherwise keep as it was', () => {
		const job = values('heartbeat');
		job.config.ignoreUnfinished = false;
		expect(monitorBody(job)).toMatchObject({ config: { ignoreUnfinished: false }, slug: '' });
		expect(monitorBody(job)).not.toHaveProperty('runnerId');
		const web = values('http');
		web.config.certWarnDays = 0;
		expect(monitorBody(web)).toMatchObject({ config: { certWarnDays: 0 }, runnerId: '' });
		expect(monitorBody(web)).not.toHaveProperty('slug');
	});

	it('leaves out the warning for a certificate that nobody checks', () => {
		const web = values('http');
		Object.assign(web.config, { url: 'https://a.example', certWarnDays: 30 });
		expect(monitorBody(web).config).toHaveProperty('certWarnDays', 30);
		for (const change of [{ skipTlsVerify: true }, { url: 'http://a.example' }, { certDaysLeft: 14 }])
			expect(monitorBody({ ...web, config: { ...web.config, ...change } }).config).not.toHaveProperty('certWarnDays');
	});

	it('changes nothing else when it is turned off', () => {
		const config = { hostname: 'a.example', expectRecord: ' v=1 ', headers: {} };
		const monitor = {
			kind: 'heartbeat',
			name: 'x',
			config,
			intervalSeconds: 60,
			timeoutSeconds: 5,
			failuresToFire: 3
		} as Monitor;
		expect(switched(monitor, false)).toEqual({ ...monitor, enabled: false });
		expect(monitorBody(monitorValues(monitor)).failuresToFire).toBe(3);
		expect(whenItFires(monitorValues(monitor))).toBe(
			"It fires when 3 minutes pass without a report, or when the job reports 3 failures in a row. A run that starts and doesn't finish within 1 minute is a failure too."
		);
	});

	it('says when it fires', () => {
		const at = (kind: 'heartbeat' | 'tcp', intervalSeconds: number, failuresToFire: number | null = null) =>
			whenItFires({ ...values(kind), intervalSeconds, failuresToFire });
		expect(at('heartbeat', 86_400)).toBe(
			"It fires when 1 day and 1 hour pass without a report, or as soon as the job reports a failure. A run that starts and doesn't finish within 1 hour is a failure too."
		);
		expect(at('tcp', 60, 3)).toBe(
			'It looks every minute and fires after 3 failures in a row, so 1 minute and 20 seconds after the first.'
		);
		expect(at('tcp', 60)).toBe('It looks every minute and fires after 2 failures in a row, so 20 seconds after the first.');
		expect(at('tcp', 3600, 2)).toBe('It looks every hour and fires after 2 failures in a row, so 1 minute after the first.');
		expect(at('tcp', 300, 1)).toBe('It looks every 5 minutes and fires the first time something is wrong.');
		expect([each(86_400), each(7 * 86_400), each(90)]).toEqual(['day', '7 days', '90 seconds']);
		expect([lengthOf(0), lengthOf(3725), lengthOf(90_000)]).toEqual(['0 seconds', '1 hour and 2 minutes', '1 day and 1 hour']);
	});
});

describe('a long list of monitors', () => {
	const row = (
		name: string,
		component: string,
		state: Check['state'],
		extra: Partial<Monitor> = {},
		problems = 0,
		more = ''
	): MonitorRow => ({
		monitor: { name, kind: 'http', config: { url: `https://${name}.example` }, slug: '', enabled: true, ...extra } as Monitor,
		check: { state } as Check,
		component,
		problems,
		more
	});
	const rows = [
		row('wiki', '', 'ok', { enabled: false }),
		row('shop', '', 'firing'),
		row('mail', 'Mail', 'ok'),
		row('mail 10', 'Mail', 'ok', { kind: 'heartbeat', config: {}, intervalSeconds: 60 }),
		row('mail 9', 'Mail', 'unknown', { comparing: true }),
		row('photos', 'Photos', 'firing'),
		row('albums', 'Photos', 'ok')
	];
	const named = (filter: string) =>
		filterMonitors(rows, readMonitorFilter(new URLSearchParams(filter))).map((r) => r.monitor.name);

	it('is found by its state, its kind and any word about it', () => {
		expect(named('state=firing')).toEqual(['shop', 'photos']);
		expect(named('state=ok')).toEqual(['mail', 'mail 10', 'albums']);
		expect(named('state=off')).toEqual(['wiki']);
		expect(named('state=comparing')).toEqual(['mail 9']);
		expect(named('kind=heartbeat')).toEqual(['mail 10']);
		expect(named('search=photos')).toEqual(['photos', 'albums']);
		expect(named('search=mail+every')).toEqual(['mail 10']);
		expect(named('state=nonsense&kind=nonsense')).toHaveLength(7);
	});

	it('starts with the components that are in trouble, and keeps each together', () => {
		expect(byComponent(rows).map((r) => r.monitor.name)).toEqual([
			...['photos', 'albums', 'shop', 'wiki', 'mail 9', 'mail', 'mail 10']
		]);
	});

	it('counts an app report whose problems fire as firing, whatever its own check says', () => {
		const app = (name: string, problems: number, state: Check['state'] = 'ok', extra: Partial<Monitor> = {}, more = '') =>
			row(name, 'Photos', state, { kind: 'app', config: { request: 'status' }, ...extra }, problems, more);
		expect(stateOf(app('quiet', 0))).toBe('ok');
		expect(stateOf(app('noisy', 2))).toBe('firing');
		expect(stateOf(app('unanswered', 0, 'firing'))).toBe('firing');
		expect(stateOf(app('off', 2, 'ok', { enabled: false }))).toBe('off');
		// The check that says how much was left out isn't a problem, but on its own it still files under firing.
		expect(stateOf(app('left-out', 0, 'ok', {}, '1 more'))).toBe('firing');
		expect(stateOf(app('left-out-off', 0, 'ok', { enabled: false }, '1 more'))).toBe('off');
		const appRows = [app('quiet', 0), app('noisy', 2), app('unanswered', 0, 'firing')];
		// The filter Firing shows the one whose problems fire, and it sorts with the firing ones.
		expect(filterMonitors(appRows, readMonitorFilter(new URLSearchParams('state=firing'))).map((r) => r.monitor.name)).toEqual([
			'noisy',
			'unanswered'
		]);
		expect(byComponent(appRows).map((r) => r.monitor.name)).toEqual(['noisy', 'unanswered', 'quiet']);
	});
});

describe('the history of a monitor', () => {
	const now = Date.parse('2026-12-22T14:20:00Z');
	const hour = (ago: number, runs: number, failures: number, averageMs: number | null): MonitorHour => ({
		...{ hour: new Date(Date.parse('2026-12-22T14:00:00Z') - ago * 3_600_000).toISOString(), runs, failures, averageMs },
		...{ lowMs: averageMs && averageMs / 2, highMs: averageMs && averageMs * 2 }
	});

	it('joins hours into steps, weighed by how many checks worked', () => {
		const steps = stepsOf([hour(30 * 24, 60, 0, 999), hour(1, 60, 30, 40), hour(0, 10, 0, 100)], '7', now);
		expect(steps).toHaveLength(84);
		expect(steps.at(-1)).toMatchObject({ runs: 70, failures: 30, low: 20, average: 55, high: 200 });
		expect(new Date(steps.at(-1)!.to).toISOString()).toBe('2026-12-22T15:00:00.000Z');
		expect(steps[0]).toMatchObject({ runs: 0, average: null });
		expect(together(steps)).toEqual({ runs: 70, failures: 30, average: 55 });
	});

	it('claims nothing about hours when nothing worked or nothing was checked', () => {
		const [down, idle] = [hour(1, 60, 60, null), hour(0, 0, 0, null)];
		const steps = stepsOf([down], '1', now).slice(-2);
		expect(steps.map(stepText)).toEqual(['None of 60 checks worked', 'Not checked']);
		expect(together(stepsOf([down, idle], '1', now)).average).toBeNull();
	});

	it('is not pressed flat by one slow answer', () => {
		const hours = Array.from({ length: 24 }, (_, i) => hour(i, 60, 0, 40));
		hours[3]!.highMs = 9_000;
		expect(topOf(stepsOf(hours, '1', now))).toBe(100);
	});

	it('has a middle to its scale, however fast the answers are', () => {
		for (const ms of [null, 0, 1]) expect(topOf(stepsOf([hour(0, 60, 0, ms)], '1', now))).toBe(2);
		expect([0, 0.4, 1, 999, 1400, 12_000].map(milliseconds)).toEqual([
			'under 1 ms',
			'under 1 ms',
			'1 ms',
			'999 ms',
			'1.4 s',
			'12 s'
		]);
	});

	it('says how long a run took only when both ends are known', () => {
		const run = { startedAt: '2026-12-22T03:00:00Z', endedAt: '2026-12-22T03:12:04Z' };
		expect(took(run)).toBe(724_000);
		expect(took({ ...run, startedAt: null })).toBeUndefined();
	});

	it('compares with what the other tool said, and does not wait for one that only tells of trouble', () => {
		const other = { id: 'chk_1', name: 'x', source: 'Kuma', state: 'ok', since: '', muted: false, inIncident: false } as const;
		const c: Comparison = { monitorId: 'mon_1', kind: 'kuma', state: 'ok', since: '', noReport: false, differSince: null, other };
		expect(agreement(c)).toBe('agree');
		expect(agreement({ ...c, state: 'firing' })).toBe('unknown');
		expect(agreement({ ...c, state: 'firing', differSince: '2026-12-22T14:00:00Z' })).toBe('differ');
		expect(agreement({ ...c, noReport: true, state: 'unknown' })).toBe('unknown');
		const { other: _, ...quiet } = c;
		expect(agreement(quiet)).toBe('quiet');
		// Down here while a tool that only tells of trouble says nothing: that's what comparing is for.
		expect(agreement({ ...quiet, state: 'firing' })).toBe('alone');
		expect(agreement({ ...c, state: 'firing', other: { ...other, state: 'unknown' } })).toBe('alone');
		expect(agreement({ ...c, other: { ...other, state: 'firing' } })).toBe('unknown');
	});
});

describe('setup instructions', () => {
	const address = 'https://firstline.example/ingest/fli_abc';

	it('have the exact address for every tool', () => {
		for (const { value } of choices('sources')) {
			const setup = setupFor(value, address);
			const everything = JSON.stringify(setup);
			expect(everything, value).toContain(address);
			expect(everything, value).not.toContain('YOUR-ADDRESS');
			expect(setup.steps, value).not.toHaveLength(0);
		}
	});

	it('give Healthchecks a body that is JSON once it is filled in', () => {
		const body = setupFor('healthchecks', address).steps[2]!.code!.text;
		const filled = body.replace('$NAME_JSON', '"Nightly \\"big\\" backup"').replace('$CODE', '4ba4').replace('$STATUS', 'down');
		expect(JSON.parse(filled)).toMatchObject({ code: '4ba4', name: 'Nightly "big" backup', status: 'down' });
	});

	it('quote the address for a shell', () => {
		expect(shellQuoted("a'b")).toBe(`'a'\\''b'`);
		expect(setupFor('netdata', address).steps[1]!.code!.text).toContain(`\n        '${address}'\n}`);
		expect(heartbeatSetup(address)[2]!.code!.text).toContain(`url='${address}'\n`);
		expect(heartbeatSetup(address, { schedule: '0 3 * * *' })[1]!.code!.text).toMatch(/^0 3 \* \* \* .*\/\$\?$/);
	});

	it('show a message that the mapping reads', () => {
		const config = { arrayPath: 'data.alerts', key: 'target.id', name: 'target.title', state: 'result', firing: ['broken'] };
		const code = setupFor('webhook', address, config).steps[1]!.code!.text;
		expect(code).toContain('{"data":{"alerts":[{"target":{"id":"garage-freezer","title":"Garage freezer"},"result":"broken"');
	});
});

describe('webhook mapping', () => {
	it('reads its own example', () => {
		for (const mapping of [usualMapping, mappingOf({ arrayPath: 'a.b', state: 'x.y', key: 'x.id', firing: ['off'] })]) {
			const read = readMessage(mapping, JSON.stringify(exampleMessage(mapping)));
			expect(read).toMatchObject({ heard: [{ key: 'garage-freezer', state: 'firing' }] });
		}
	});

	it('says what is wrong with a message', () => {
		const problem = (text: string, mapping = usualMapping) => {
			const read = readMessage(mapping, text);
			return 'problem' in read ? read.problem : undefined;
		};
		expect(problem('{')).toBe("This isn't valid JSON.");
		expect(problem('{}')).toContain('which check this is');
		expect(problem('{"key":"a"}')).toContain("There's nothing at “status”");
		expect(problem('{"key":"a","status":"odd"}')).toContain('“odd” at “status” is neither');
		expect(problem('{"key":"a","status":"OK","labels":[1]}')).toContain('names with values');
		expect(problem('{"key":"a"}', { ...usualMapping, arrayPath: 'list' })).toContain('no list at “list”');
		expect(problem('{"key":7,"status":"OK","labels":{"n":1}}')).toBeUndefined();
	});

	it('stores only what is unusual', () => {
		expect(mappingConfig(usualMapping)).toEqual({});
		expect(mappingConfig({ ...usualMapping, key: 'id', ok: ['fine'] })).toEqual({ key: 'id', ok: ['fine'] });
		expect(mappingOf({ key: 'id' })).toEqual({ ...usualMapping, key: 'id' });
		expect(mappingOf(null)).toEqual(usualMapping);
	});
});

describe('maintenance', () => {
	const local = (day: number, hour = 0, minute = 0) => new Date(2026, 11, day, hour, minute);
	const now = local(20, 12).getTime(); // A Sunday.
	const window = (id: string, from: Date, to: Date, extra: Partial<Maintenance> = {}) =>
		({
			id,
			startsAt: from.toISOString(),
			endsAt: to.toISOString(),
			status: 'scheduled',
			componentIds: ['a'],
			...extra
		}) as Maintenance;

	it('sorts into now, the coming days and the months before', () => {
		const list = [
			window('later', local(28, 21), local(28, 22)),
			window('evening', local(21, 21), local(21, 22)),
			window('morning', local(21, 8), local(21, 9)),
			window('running', local(20, 11), local(20, 13), { status: 'active' }),
			window('done', local(2, 8), local(2, 9), { status: 'completed' }),
			window('off', new Date(2026, 10, 2), new Date(2026, 10, 3), { status: 'cancelled' })
		];
		const { active, days, months } = agenda(list);
		expect(active.map((m) => m.id)).toEqual(['running']);
		expect(days.map((d) => [d.key, d.windows.map((m) => m.id)])).toEqual([
			['2026-12-21', ['morning', 'evening']],
			['2026-12-28', ['later']]
		]);
		expect(months.map((m) => m.key)).toEqual(['2026-12', '2026-11']);
	});

	it('lays out whole weeks, and shows work on every day it touches', () => {
		const list = [
			window('night', local(26, 23), local(27, 1)),
			window('midnight', local(24, 22), local(25)),
			window('off', local(22), local(23), { status: 'cancelled' })
		];
		const monday = calendar(list, now, 2);
		expect(monday[0]![0]!.key).toBe('2026-12-14');
		expect(monday[0]![6]!).toMatchObject({ key: '2026-12-20', when: 'today' });
		expect(monday[0]![5]!.when).toBe('past');
		const busy = monday.flat().filter((day) => day.windows.length);
		expect(busy.map((day) => day.key)).toEqual(['2026-12-24', '2026-12-26', '2026-12-27']);
		expect(calendar([], now, 1, 7)[0]![0]!.key).toBe('2026-12-20');
		expect(firstWeekday('not a language')).toBe(1);
	});

	it('names times, and the day when it ends on another one', () => {
		expect(timeRange(window('x', local(20, 22), local(21, 2)))).toContain(' on ');
		expect(timeRange(window('x', local(20, 20), local(20, 22)))).not.toContain(' on ');
	});

	it('says where work stands', () => {
		const at = (extra: Partial<Maintenance>) =>
			standing({ ...window('x', local(20, 11), local(20, 13)), startedAt: null, completedAt: null, ...extra }, now);
		expect(at({ startsAt: local(20, 15, 20).toISOString() })).toBe('Starts in 3 h 20 min');
		expect(at({})).toBe('Starts any moment');
		expect(at({ status: 'active' })).toBe('1 h left');
		expect(at({ status: 'active', endsAt: local(20, 11, 59).toISOString() })).toBe('Ends any moment');
		expect(at({ status: 'cancelled' })).toBe("Didn't happen");
		const [startedAt, completedAt] = [local(19, 8).toISOString(), local(19, 8, 55).toISOString()];
		expect(at({ status: 'completed', startedAt, completedAt })).toBe('Took 55m');
		expect([roughly(0), roughly(47 * 3_600_000)]).toEqual(['1 min', '2 days']);
		const running = window('x', local(20, 11), local(20, 13));
		expect(progress({ ...running, startedAt: null }, now)).toBe(0.5);
		expect(progress({ ...running, startedAt: local(20, 11, 30).toISOString() }, now)).toBeCloseTo(1 / 3);
		expect(progress({ ...running, startedAt: null }, local(21).getTime())).toBe(1);
	});

	it('names the day of a time only when it is another one', () => {
		expect(atTime(local(20, 23), now)).toMatch(/^at /);
		expect(atTime(local(21, 2), now)).toMatch(/^tomorrow at /);
		expect(atTime(local(30, 23), now)).toMatch(/^on Wednesday.* at /);
		expect(endIfStartedNow(window('x', local(30, 21), local(30, 23)), now)).toEqual(local(20, 14));
	});

	it('starts in the evening, or soon when the evening has begun', () => {
		expect(usualStart(local(23), now)).toEqual(local(23, 21));
		expect(usualStart(local(20), local(20, 21, 10).getTime())).toEqual(local(20, 21, 30));
		expect(usualStart(local(20), local(20, 21, 30).getTime())).toEqual(local(20, 22));
	});

	it('finds what goes down along with it, and what else is planned then', () => {
		const all = [component('Cameras', ['vega']), component('vega'), component('Mail')];
		expect(alongside(all, ['vega']).map((c) => c.name)).toEqual(['Cameras']);
		expect(alongside(all, ['vega', 'cameras'])).toEqual([]);
		expect(alongside(all, [])).toEqual([]);

		const planned = [
			window('same', local(21, 8), local(21, 10)),
			window('elsewhere', local(21, 8), local(21, 10), { componentIds: ['b'] }),
			window('over', local(21, 8), local(21, 10), { status: 'cancelled' }),
			window('before', local(21, 7), local(21, 9))
		];
		const draft = { id: 'same', startsAt: local(21, 9).toISOString(), endsAt: local(21, 11).toISOString(), componentIds: ['a'] };
		expect(clashes(draft, planned)).toEqual([]);
		expect(clashes({ ...draft, id: undefined }, planned).map((m) => m.id)).toEqual(['same']);
		expect(clashes({ ...draft, endsAt: undefined }, planned)).toEqual([]);
	});
});

describe('runbooks', () => {
	const components = [component('Photos'), component('Mail', [], { critical: true }), component('Files')];
	const checks = [check('photos-db port', { componentId: 'photos' }), check('Files website', { componentId: 'files' })];

	it('reach components by name and checks by pattern', () => {
		const reached = runbookReach({ components: ['mail', 'wiki'], checks: ['photos*'] }, components, checks);
		expect(reached.components.map((c) => c.name)).toEqual(['Mail']);
		expect(reached.missing).toEqual(['wiki']);
		expect(reached.checks.map((c) => c.name)).toEqual(['photos-db port']);
	});

	it('are recognised by their first line of text', () => {
		expect(excerpt('# Mail\n\n1. Look at the **queue** in `mailq`.\n2. Wait.')).toBe('Look at the queue in mailq.');
		expect(excerpt('---\nSee [the wiki](https://a.example).')).toBe('See the wiki.');
		expect(excerpt('`script_rerun-backup` is _safe_.')).toBe('script_rerun-backup is safe.');
		expect(excerpt('')).toBe('');
		expect(withoutTitle('# Mail\n\nText', 'mail')).toBe('Text');
		expect(withoutTitle('# Mail queue\n\nText', 'Mail')).toBe('# Mail queue\n\nText');
		expect(excerpt('x'.repeat(300))).toHaveLength(140);
	});

	it('are missed most where it is critical', () => {
		expect(uncovered([{ components: [], checks: ['photos*'] }], components, checks).map((c) => c.name)).toEqual([
			'Mail',
			'Files'
		]);
	});

	it("don't cover anything while the responder can't see them", () => {
		const book = { components: ['mail'], checks: [] };
		const names = (more: object) => uncovered([{ ...book, ...more }], components, checks).map((c) => c.name);
		expect(names({})).not.toContain('Mail');
		expect(names({ draft: true })).toContain('Mail');
		expect(names({ paused: true })).toContain('Mail');
	});
});

describe('uptime', () => {
	const day = (extra = {}) => ({
		date: '2026-12-12',
		worst: 'operational' as const,
		outageSeconds: 0,
		degradedSeconds: 0,
		hasData: true,
		...extra
	});

	it('never rounds trouble away', () => {
		expect([100, 99.9999, 99.987, 98.76, 0].map(percentText)).toEqual(['100%', '99.999%', '99.98%', '98.7%', '0.0%']);
		expect(percentText(null)).toBe('No data');
	});

	it('says what happened on a day', () => {
		expect(dayText(day())).toBe('Nothing wrong');
		expect(dayText(day({ hasData: false }))).toBe('No data');
		expect(dayText(day({ worst: 'outage', outageSeconds: 840, degradedSeconds: 60 }))).toBe('Down for 14m, degraded for 1m');
		expect(dayText(day({ worst: 'maintenance' }))).toBe('In maintenance for a while');
		expect(barDate(day())).toContain('12');
	});

	it('starts at the latest trouble', () => {
		const days = [day(), day({ worst: 'outage' }), day({ worst: 'maintenance' }), day()];
		expect(notableDay(days)).toBe(1);
		expect(notableDay([day(), day()])).toBe(1);
		expect(uptimeSummary({ componentId: 'a', days, percent: 99.5 })).toBe('99.50% uptime, 1 day with trouble in 4');
	});
});
