import { describe, expect, it } from 'vitest';
import type { Message, Page, PageDelivery, Question, TimelineEntry, ToolCall, Update } from '#lib/api/index.ts';
import { argumentLine, buildStory, byDay, shows, type StoryFilter, type StoryParts } from './story.ts';

const at = (minute: number, second = 0) => new Date(Date.UTC(2026, 11, 20, 3, minute, second)).toISOString();
let next = 0;
const entry = (
	kind: TimelineEntry['kind'],
	createdAt: string,
	data: object = {},
	actor: TimelineEntry['actor'] = { kind: 'system' }
) => ({ id: `tml_${++next}`, seq: next, kind, createdAt, data, actor, title: kind, body: '' }) as TimelineEntry;
const message = (id: string, kind: Message['kind'], createdAt: string, extra: Partial<Message> = {}) =>
	({
		id,
		kind,
		direction: kind === 'text' ? 'out' : 'in',
		createdAt,
		deliverAfter: createdAt,
		deliveredAt: createdAt,
		...extra
	}) as Message;
const call = (id: string, requestedAt: string, extra: Partial<ToolCall> = {}) =>
	({ id, requestedAt, startedAt: requestedAt, decision: 'allow', class: 'read', status: 'succeeded', ...extra }) as ToolCall;
const question = (id: string, createdAt: string, extra: Partial<Question> = {}) =>
	({ id, createdAt, answeredAt: null, ...extra }) as Question;

const story = (parts: Partial<StoryParts>) =>
	buildStory({ timeline: [], messages: [], toolCalls: [], questions: [], pages: [], updates: [], ...parts });
const kinds = (parts: Partial<StoryParts>) => story(parts).map((item) => item.kind);

describe('buildStory', () => {
	it('puts everything in time order, with the opening first among equals', () => {
		const made = story({
			timeline: [entry('alert', at(0)), entry('opened', at(0))],
			messages: [message('m', 'text', at(2))],
			toolCalls: [call('c', at(1))]
		});
		expect(made.map((item) => (item.kind === 'event' ? item.entry.kind : item.kind))).toEqual([
			'opened',
			'alert',
			'call',
			'said'
		]);
	});

	it('orders by time and not by text, because the server leaves out zeros at the end', () => {
		const made = story({
			messages: [message('b', 'text', '2026-12-20T03:00:00.5Z'), message('a', 'text', '2026-12-20T03:00:00Z')]
		});
		expect(made.map((item) => item.id)).toEqual(['a', 'b']);
	});

	it('says why people were paged before saying that they were', () => {
		const page = {
			id: 'p',
			deliveries: [{ id: 'd', round: 0, step: 0, createdAt: '2026-12-20T03:00:00.004Z' }]
		} as unknown as Page;
		const raised = entry('page', '2026-12-20T03:00:00.009Z', { pageId: 'p' });
		expect(kinds({ timeline: [raised], pages: [page] })).toEqual(['event', 'paging']);
	});

	it('tells a message, call, question, answer and update once', () => {
		const parts: Partial<StoryParts> = {
			timeline: [
				entry('message', at(1), { messageId: 'm' }, { kind: 'user', id: 'u' }),
				entry('tool', at(2, 9), { toolCallId: 'c' }, { kind: 'agent', id: 'r' }),
				entry('question', at(3), { questionId: 'q' }, { kind: 'agent', id: 'r' }),
				entry('answer', at(4), { questionId: 'q' }, { kind: 'user', id: 'u' }),
				entry('update', at(5), { updateId: 'p' })
			],
			messages: [message('m', 'human', at(1)), message('a', 'answer', at(4), { refId: 'q' })],
			toolCalls: [call('c', at(2))],
			questions: [question('q', at(3), { answeredAt: at(4), answer: 'Yes' })],
			updates: [{ id: 'p', createdAt: at(5) } as Update]
		};
		expect(kinds(parts)).toEqual(['person', 'call', 'question', 'answer', 'update']);
	});

	it("doesn't take one answer for another that was given at the same time", () => {
		const answered = question('q', at(3), { answeredAt: at(4), answer: 'Yes' });
		const messages = [
			message('late', 'answer', at(9), { refId: 'q', body: 'Yes' }),
			message('other', 'answer', at(4), { refId: 'gone', body: 'No' }),
			message('bare', 'answer', at(4), { refId: '', body: 'Yes' }),
			message('else', 'answer', at(4), { refId: '', body: 'Maybe' })
		];
		const left = story({ questions: [answered], messages }).filter((item) => item.kind === 'person');
		expect(left.map((item) => item.id)).toEqual(['other', 'else']);
	});

	it('keeps an entry whose record is missing, rather than losing what happened', () => {
		expect(
			kinds({ timeline: [entry('tool', at(1), { toolCallId: 'gone' }), entry('update', at(2), null as unknown as object)] })
		).toEqual(['event', 'event']);
	});

	it('splits an approval into asking, deciding and running', () => {
		const parts: Partial<StoryParts> = {
			timeline: [
				entry('approval', at(1), { toolCallId: 'c' }, { kind: 'agent', id: 'r' }),
				entry('approval', at(9), { toolCallId: 'c' }, { kind: 'user', id: 'u' }),
				entry('tool', at(10), { toolCallId: 'c' }, { kind: 'agent', id: 'r' })
			],
			toolCalls: [call('c', at(1), { decision: 'ask', startedAt: at(9, 30) })]
		};
		expect(kinds(parts)).toEqual(['asked', 'event', 'call']);
		const pending = {
			...parts,
			timeline: parts.timeline!.slice(0, 1),
			toolCalls: [call('c', at(1), { decision: 'ask', startedAt: null })]
		};
		expect(kinds(pending)).toEqual(['asked']);
	});

	it('says when nobody decided in time', () => {
		expect(
			kinds({
				timeline: [
					entry('approval', at(1), { toolCallId: 'c' }, { kind: 'agent', id: 'r' }),
					entry('approval', at(50), { toolCallId: 'c' })
				],
				toolCalls: [call('c', at(1), { decision: 'ask', status: 'expired', startedAt: null })]
			})
		).toEqual(['asked', 'event']);
	});

	it('shows that an update was corrected later', () => {
		const update = { id: 'p', createdAt: at(1), editedAt: at(8) } as Update;
		expect(
			kinds({
				updates: [update],
				timeline: [entry('update', at(1), { updateId: 'p' }), entry('update', at(8), { updateId: 'p' })]
			})
		).toEqual(['update', 'event']);
	});

	it('gives each step of each round of a page its own moment', () => {
		const delivery = (id: string, step: number, round: number, minute: number) =>
			({ id, step, round, createdAt: at(minute) }) as PageDelivery;
		const page = {
			id: 'p',
			deliveries: [delivery('d3', 1, 0, 11), delivery('d1', 0, 0, 1), delivery('d2', 0, 0, 1), delivery('d4', 0, 1, 21)]
		} as Page;
		const made = story({ pages: [page] });
		expect(made.map((item) => item.kind === 'paging' && item.deliveries.map((d) => d.id))).toEqual([
			['d1', 'd2'],
			['d3'],
			['d4']
		]);
	});

	it("shows the responder's own reminder when it's due, not when it was set", () => {
		const later = { deliverAfter: at(30) };
		expect(kinds({ messages: [message('f', 'followup', at(1), { ...later, deliveredAt: null })] })).toEqual([]);
		expect(story({ messages: [message('f', 'followup', at(1), later)] })[0]!.at).toBe(at(30));
	});
});

describe('shows', () => {
	const everything = story({
		timeline: [entry('opened', at(0)), entry('note', at(5)), entry('approval', at(6), { toolCallId: 'x' }, { kind: 'user' })],
		messages: [message('b', 'brief', at(1)), message('t', 'text', at(2))],
		toolCalls: [
			call('c', at(3)),
			call('p', at(4), { class: 'platform' }),
			call('f', at(4), { class: 'platform', status: 'failed' })
		],
		updates: [{ id: 'u', createdAt: at(7) } as Update]
	});
	const seen = (filter: StoryFilter) =>
		everything.filter((item) => shows(item, filter)).map((item) => (item.kind === 'event' ? item.entry.kind : item.kind));

	it('leaves out repeats in the whole story', () => {
		expect(seen('all')).toEqual(['opened', 'said', 'call', 'call', 'note', 'approval', 'update']);
	});

	it('has every call and decision among the actions, and everything written in the conversation', () => {
		expect(seen('actions')).toEqual(['call', 'call', 'call', 'approval']);
		expect(seen('conversation')).toEqual(['told', 'said', 'note']);
		expect(seen('public')).toEqual(['update']);
	});
});

it('groups by day', () => {
	const made = story({
		timeline: [
			entry('opened', '2026-12-18T12:00:00Z'),
			entry('note', '2026-12-20T12:00:00Z'),
			entry('note', '2026-12-20T13:00:00Z')
		]
	});
	expect(byDay(made).map((d) => d.items.length)).toEqual([1, 2]);
});

it('writes arguments on one line', () => {
	expect(argumentLine({ container: 'photos-db', lines: 200, deep: { a: 1 } })).toBe(
		'container: photos-db, lines: 200, deep: {"a":1}'
	);
	expect(argumentLine({})).toBe('');
	expect(argumentLine(null)).toBe('');
});
