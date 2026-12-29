import { describe, expect, it } from 'vitest';
import type { Check, Incident, IncidentCheck, Page, Question, Run, ToolCall } from '#lib/api/index.ts';
import {
	checksOf,
	holdsOpen,
	lasted,
	mostPressing,
	openingPages,
	pagesAt,
	raisingPages,
	resolvesWhen,
	resolvingEnds,
	unansweredPage,
	type Resolution
} from './incident.ts';

const check = (id: string, extra: Partial<Check> = {}) =>
	({ id, state: 'firing', muted: false, impact: null, reportedImpact: 'outage', ...extra }) as Check;
const link = (checkId: string, joinedAt: string, clearedAt: string | null = null) =>
	({ checkId, joinedAt, clearedAt }) as IncidentCheck;
const page = (id: string, status: Page['status'], createdAt: string) => ({ id, status, createdAt }) as Page;

it('puts what waits for a person first, then the worst, then the newest', () => {
	const incident = (id: string, severity: Incident['severity'], activeSince: string) =>
		({ id, severity, activeSince }) as Incident;
	const open = [
		incident('old', 'major', '1'),
		incident('new', 'major', '2'),
		incident('worst', 'critical', '0'),
		incident('asks', 'minor', '0')
	];
	expect(mostPressing(open, new Set(['asks'])).map((i) => i.id)).toEqual(['asks', 'worst', 'new', 'old']);
});

it('knows when a severity pages people', () => {
	expect(pagesAt('critical', 'major', true)).toBe(true);
	expect(pagesAt('minor', 'major', false)).toBe(false);
	expect(pagesAt('critical', 'never', false)).toBe(false);
	expect(pagesAt('critical', undefined, false)).toBe(false);
});

it('pages for major ones on auto only while no responder could take them', () => {
	expect(pagesAt('major', 'auto', true)).toBe(false);
	expect(pagesAt('critical', 'auto', true)).toBe(true);
	expect(pagesAt('major', 'auto', false)).toBe(true);
	expect(pagesAt('minor', 'auto', false)).toBe(false);
});

describe('who hears about a severity', () => {
	const paging = { onOpenSeverity: 'major', alwaysSeverity: 'critical' } as const;
	const raised = (severity: Incident['severity'], extra = {}) => ({
		severity,
		paging,
		responderReady: true,
		affected: [],
		...extra
	});
	const opened = { severity: 'minor' as const, activeSince: '2026-12-20T03:00:00Z' };
	const out = (extra: Partial<Page>, severity?: Incident['severity'], at = '2026-12-20T03:00:00.5Z') =>
		({
			status: 'active',
			urgency: 'normal',
			reasons: severity ? [{ kind: 'severity', severity, at, text: '' }] : [],
			...extra
		}) as Page;
	const hears = (severity: Incident['severity'], ...pages: Page[]) => raisingPages(raised(severity), opened, pages);

	it('says when that can wait for working hours', () => {
		expect(openingPages(raised('critical'))).toMatch(/whatever the hour/);
		expect(openingPages(raised('major'))).toMatch(/waits until someone is/);
		expect(openingPages(raised('major', { affected: [{ alwaysPage: true }] }))).toMatch(/whatever the hour/);
		expect(openingPages(raised('minor'))).toBeUndefined();
		expect(openingPages(raised('critical', { paging: undefined }))).toBeUndefined();
	});

	it('is nobody new while a page is out, unless that becomes urgent', () => {
		expect(hears('critical', out({ urgency: 'urgent' }))).toMatch(/sends no new message/);
		expect(hears('major', out({}))).toMatch(/sends no new message/);
		expect(hears('major', out({ status: 'held' }))).toMatch(/waits for working hours/);
		expect(hears('critical', out({}))).toMatch(/becomes urgent and starts over/);
		expect(hears('critical', out({ status: 'held' }))).toMatch(/becomes urgent and goes out now/);
		expect(hears('critical', out({ status: 'acked' }))).toMatch(/^Whoever is on call is paged/);
	});

	it('is nobody when there was a page for it since the incident opened', () => {
		const over = { status: 'acked' as const };
		expect(hears('critical', out(over, 'critical'))).toMatch(/doesn't raise another/);
		expect(hears('major', out(over, 'critical'))).toMatch(/doesn't raise another/);
		expect(hears('critical', out(over, 'major'))).toMatch(/^Whoever is on call is paged/);
		expect(hears('critical', out(over, 'critical', '2026-12-19T03:01:00Z'))).toMatch(/^Whoever is on call is paged/);
	});

	it('is nobody when the severity goes down or stays', () => {
		expect(raisingPages(raised('major'), { ...opened, severity: 'critical' }, [])).toBeUndefined();
		expect(raisingPages(raised('critical'), { ...opened, severity: 'critical' }, [])).toBeUndefined();
	});
});

it('counts a check the way the server does', () => {
	expect(holdsOpen(check('a'))).toBe(true);
	expect(holdsOpen(check('a', { muted: true }))).toBe(false);
	expect(holdsOpen(check('a', { impact: 'none' }))).toBe(false);
	expect(holdsOpen(check('a', { impact: 'degraded', reportedImpact: 'none' }))).toBe(true);
	expect(holdsOpen(check('a', { state: 'unknown' }))).toBe(false);
});

it('lists failing checks first, and none once the incident is over', () => {
	const checks = [check('a', { state: 'ok' }), check('b'), check('c')];
	const links = [link('a', '01', '05'), link('c', '03'), link('b', '02'), link('deleted', '00')];
	expect(checksOf(checks, links, { status: 'identified' }).map((c) => [c.check.id, c.failing])).toEqual([
		['b', true],
		['c', true],
		['a', false]
	]);
	expect(checksOf(checks, links, { status: 'resolved' }).some((c) => c.failing)).toBe(false);
});

it('says what resolving ends, and nothing when it ends nothing', () => {
	expect(
		resolvingEnds({
			toolCalls: [{ status: 'pending_approval', tool: 'docker_restart' }] as ToolCall[],
			questions: [{ status: 'open' }, { status: 'answered' }] as Question[],
			pages: [page('p', 'active', '01')],
			runs: [{ endedAt: null }] as Run[]
		})
	).toEqual([
		"docker_restart won't run, because nobody approved it.",
		'1 open question from the responder is withdrawn.',
		'Paging stops.',
		'The responder stops working on it.'
	]);
	const nothing = { toolCalls: [], questions: [], pages: [], runs: [] };
	expect(resolvingEnds(nothing)).toEqual([]);
	const script = { ...nothing, toolCalls: [{ status: 'running', tool: 'run_command' }] as ToolCall[] };
	expect(resolvingEnds(script)).toEqual(["An approved command that hasn't ended yet is stopped, even halfway."]);
	expect(resolvingEnds({ ...nothing, byHand: ['Photos'] })).toEqual(['The impact that was set by hand on Photos is cleared.']);
});

describe('unansweredPage', () => {
	const open = { status: 'investigating', activeSince: '02' } as const;

	it('keeps asking when everybody was tried and nobody answered', () => {
		expect(unansweredPage([page('a', 'exhausted', '03')], open)?.id).toBe('a');
	});

	it('looks only at the newest page since it opened', () => {
		expect(unansweredPage([page('a', 'exhausted', '03'), page('b', 'acked', '04')], open)).toBeUndefined();
		expect(unansweredPage([page('a', 'exhausted', '01')], open)).toBeUndefined();
		expect(unansweredPage([page('a', 'active', '03')], { ...open, status: 'resolved' })).toBeUndefined();
	});
});

describe('resolvesWhen', () => {
	const base: Resolution = {
		automatic: true,
		holdResolve: false,
		ownerKind: 'agent',
		owner: '',
		failing: 1,
		working: false,
		asking: false,
		byHand: [],
		resolveSeconds: 300
	};

	it('says what it waits for', () => {
		expect(resolvesWhen(base)).toBe('It resolves by itself once every check has been fine for 5 minutes.');
		expect(resolvesWhen({ ...base, failing: 0, asking: true })).toMatch(/dealt with/);
		expect(resolvesWhen({ ...base, failing: 0, working: true })).toMatch(/finished/);
		expect(resolvesWhen({ ...base, failing: 0 })).toMatch(/lasted 5 minutes/);
	});

	it('says that an impact set by hand keeps it open, since no check will ever clear that', () => {
		expect(resolvesWhen({ ...base, failing: 0, byHand: ['Photos'] })).toBe(
			'No check fails any more, but it stays open because someone set the impact on Photos by hand. Clear that when Photos works, or resolve the incident yourself.'
		);
		expect(resolvesWhen({ ...base, byHand: ['Photos', 'Files'] })).toBe(
			'It resolves by itself once every check has been fine for 5 minutes and the impact that was set by hand on Photos and Files is cleared.'
		);
	});

	it('says why it never ends by itself', () => {
		expect(resolvesWhen({ ...base, ownerKind: 'user', owner: 'Ada has' })).toMatch(/because Ada has it/);
		expect(resolvesWhen({ ...base, automatic: false })).toMatch(/opened by hand/);
		expect(resolvesWhen({ ...base, holdResolve: true, ownerKind: 'user' })).toMatch(/asked for here/);
	});
});

it('says how long an incident took from when it first opened, also when it came back', () => {
	const times = { openedAt: '2026-12-20T03:24:18Z', activeSince: '2026-12-20T03:39:18Z', resolvedAt: '2026-12-20T03:48:15Z' };
	expect(lasted(times)).toBe((23 * 60 + 57) * 1000);
	expect(lasted({ openedAt: times.openedAt, resolvedAt: null })).toBe(0);
});
