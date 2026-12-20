import { describe, expect, it } from 'vitest';
import type { Page, PageReason, Question, ToolCall } from '#lib/api/index.ts';
import { collectNeeds, exactGrant } from './collect.ts';

const call = (id: string, incidentId: string, requestedAt = '2026-01-01T00:05:00Z') =>
	({ id, incidentId, requestedAt }) as ToolCall;
const question = (id: string, incidentId: string, createdAt = '2026-01-01T00:06:00Z') =>
	({ id, incidentId, createdAt }) as Question;
const page = (id: string, incidentId: string, reasons: Partial<PageReason>[], extra: Partial<Page> = {}) =>
	({ id, incidentId, reasons, urgency: 'normal', status: 'active', createdAt: '2026-01-01T00:01:00Z', ...extra }) as Page;

describe('collectNeeds', () => {
	it('counts an approval and the page about it as one thing', () => {
		const groups = collectNeeds({
			approvals: [call('c1', 'i1')],
			questions: [],
			pages: [page('p1', 'i1', [{ kind: 'approval', refId: 'c1' }])]
		});
		expect(groups).toHaveLength(1);
		expect(groups[0]!.needs.map((n) => n.id)).toEqual(['c1']);
		expect(groups[0]!.page?.id).toBe('p1');
	});

	it('keeps a page that has another reason, or one that was dealt with', () => {
		const ids = (reasons: Partial<PageReason>[]) =>
			collectNeeds({ approvals: [call('c1', 'i1')], questions: [], pages: [page('p1', 'i1', reasons)] })[0]!.needs.map(
				(n) => n.id
			);
		expect(ids([{ kind: 'approval', refId: 'c1' }, { kind: 'severity' }])).toEqual(['p1', 'c1']);
		expect(ids([{ kind: 'question', refId: 'q-answered' }])).toEqual(['p1', 'c1']);
	});

	it('puts urgent pages first, then pages, then the oldest', () => {
		const groups = collectNeeds({
			approvals: [call('late', 'i1', '2026-01-01T03:00:00Z'), call('early', 'i2', '2026-01-01T01:00:00Z')],
			questions: [question('q', 'i3')],
			pages: [
				page('p3', 'i3', [{ kind: 'question', refId: 'q' }]),
				page('p4', 'i4', [{ kind: 'severity' }], { urgency: 'urgent' }),
				page('p5', 'i5', [{ kind: 'requested' }], { status: 'held' })
			]
		});
		expect(groups.map((g) => g.incidentId)).toEqual(['i4', 'i3', 'i5', 'i2', 'i1']);
	});
});

describe('exactGrant', () => {
	const allows = (grant: Record<string, string>, name: string, value: string) => new RegExp(`^(?:${grant[name]})$`).test(value);

	it('matches the approved values and nothing wider', () => {
		const grant = exactGrant({ path: '/srv/a.b*', lines: 200, deep: { b: [1, 'x'], a: null } });
		expect(allows(grant, 'path', '/srv/a.b*')).toBe(true);
		expect(allows(grant, 'path', '/srv/axb/etc')).toBe(false);
		expect(allows(grant, 'lines', '200')).toBe(true);
		expect(allows(grant, 'lines', '2000')).toBe(false);
		expect(allows(grant, 'deep', '{"a":null,"b":[1,"x"]}')).toBe(true);
	});

	it('has nothing to say about calls without arguments', () => {
		expect(exactGrant({})).toEqual({});
		expect(exactGrant(null)).toEqual({});
	});
});
