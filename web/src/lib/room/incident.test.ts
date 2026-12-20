import { describe, expect, it } from 'vitest';
import type { Check, Incident, IncidentCheck, Page, Question, Run, ToolCall } from '#lib/api/index.ts';
import {
	checksOf,
	holdsOpen,
	mostPressing,
	pagesAt,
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
	expect(pagesAt('critical', 'major')).toBe(true);
	expect(pagesAt('minor', 'major')).toBe(false);
	expect(pagesAt('critical', 'never')).toBe(false);
	expect(pagesAt('critical', undefined)).toBe(false);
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
	expect(resolvingEnds({ toolCalls: [], questions: [], pages: [], runs: [] })).toEqual([]);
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
		resolveSeconds: 300
	};

	it('says what it waits for', () => {
		expect(resolvesWhen(base)).toBe('It resolves by itself once every check has been fine for 5 minutes.');
		expect(resolvesWhen({ ...base, failing: 0, asking: true })).toMatch(/dealt with/);
		expect(resolvesWhen({ ...base, failing: 0, working: true })).toMatch(/finished/);
		expect(resolvesWhen({ ...base, failing: 0 })).toMatch(/lasted 5 minutes/);
	});

	it('says why it never ends by itself', () => {
		expect(resolvesWhen({ ...base, ownerKind: 'user', owner: 'Tom has' })).toMatch(/because Tom has it/);
		expect(resolvesWhen({ ...base, automatic: false })).toMatch(/opened by hand/);
		expect(resolvesWhen({ ...base, holdResolve: true, ownerKind: 'user' })).toMatch(/asked for here/);
	});
});
