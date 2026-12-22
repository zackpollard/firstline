import { describe, expect, it } from 'vitest';
import type { Page, PageReason, Question, ToolCall } from '#lib/api/index.ts';
import { argumentText, collectNeeds, escapePattern, settled } from './collect.ts';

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

	it('leaves out a question that can wait, but not a page that is still out', () => {
		const quiet = { ...question('q', 'i1'), quiet: true };
		expect(collectNeeds({ approvals: [], questions: [quiet], pages: [] })).toEqual([]);
		const [group] = collectNeeds({
			approvals: [],
			questions: [quiet, question('q2', 'i1')],
			pages: [page('p1', 'i1', [{ kind: 'question', refId: 'q' }])]
		});
		expect(group!.needs.map((n) => n.id)).toEqual(['p1', 'q2']);
	});

	it('puts a page that nobody answered first, then urgent pages, then pages, then the oldest', () => {
		const groups = collectNeeds({
			approvals: [call('late', 'i1', '2026-01-01T03:00:00Z'), call('early', 'i2', '2026-01-01T01:00:00Z')],
			questions: [question('q', 'i3')],
			pages: [
				page('p3', 'i3', [{ kind: 'question', refId: 'q' }]),
				page('p4', 'i4', [{ kind: 'severity' }], { urgency: 'urgent' }),
				page('p5', 'i5', [{ kind: 'requested' }], { status: 'held' }),
				page('p6', 'i6', [{ kind: 'requested' }], { status: 'exhausted' })
			]
		});
		expect(groups.map((g) => g.incidentId)).toEqual(['i6', 'i4', 'i3', 'i5', 'i2', 'i1']);
	});
});

it('knows which reasons for a page have been dealt with', () => {
	const waiting = { approvals: [call('open', 'i1')], questions: [], pages: [] };
	const reason = (kind: PageReason['kind'], refId?: string) => ({ kind, text: '', at: '', ...(refId && { refId }) });
	expect(settled(reason('approval', 'decided'), waiting)).toBe(true);
	expect(settled(reason('approval', 'open'), waiting)).toBe(false);
	expect(settled(reason('severity'), waiting)).toBe(false);
	expect(settled(reason('approval', 'decided'), undefined)).toBe(false);
});

it('writes a value the way the server compares it, with nothing in it taken for a pattern', () => {
	const matches = (value: unknown, text: string) => new RegExp(`^(?:${escapePattern(argumentText(value))})$`).test(text);
	expect(matches('/srv/a.b*', '/srv/a.b*')).toBe(true);
	expect(matches('/srv/a.b*', '/srv/axb/etc')).toBe(false);
	expect(matches(200, '2000')).toBe(false);
	expect(matches({ b: [1, 'x'], a: null }, '{"a":null,"b":[1,"x"]}')).toBe(true);
	const sent = '{"z":[9007199254740993,-1.50e+3],"a":"7 \\" 8","5":0}';
	expect(argumentText(JSON.parse(sent), sent)).toBe('{"5":0,"a":"7 \\" 8","z":[9007199254740993,-1.50e+3]}');
});
