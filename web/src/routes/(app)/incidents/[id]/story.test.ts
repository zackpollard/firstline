import { describe, expect, it } from 'vitest';
import type { Message, Page, PageDelivery, Question, RoomToolCall, TimelineEntry, Update } from '#lib/api/index.ts';
import { argumentLine, argumentsOf, buildStory, byDay, shows, type StoryFilter, type StoryParts } from './story.ts';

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
const call = (id: string, requestedAt: string, extra: Partial<RoomToolCall> = {}) =>
	({ id, requestedAt, startedAt: requestedAt, decision: 'allow', class: 'read', status: 'succeeded', ...extra }) as RoomToolCall;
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

	it('tells a suggested rule by its entry, and a refused one like any call', () => {
		const agent = { kind: 'agent' } as const;
		const suggest = (id: string, status: RoomToolCall['status']) =>
			call(id, at(1), { tool: 'suggest_rule', class: 'platform', status });
		const timeline = [entry('approval', at(1), { toolCallId: 'made' }, agent)];
		const made = story({ timeline, toolCalls: [suggest('made', 'succeeded'), suggest('refused', 'failed')] });
		expect(made.map((item) => [item.kind, shows(item, 'all'), shows(item, 'actions')])).toEqual([
			['event', true, true],
			['call', true, true]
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

	it('tells each round of messages once, with the ones that failed', () => {
		const page = {
			id: 'p',
			deliveries: [
				{ id: 'd1', round: 0, step: 0, createdAt: at(0) },
				{ id: 'd2', round: 0, step: 1, createdAt: at(5) }
			]
		} as unknown as Page;
		const timeline = [
			entry('page', at(0), { pageId: 'p' }),
			entry('page', at(0, 2), { pageId: 'p', round: 0, step: 0 }),
			entry('page', at(5, 1), { pageId: 'p', round: 0, step: 1 }),
			entry('page', at(9), { pageId: 'p' }, { kind: 'user', id: 'u' })
		];
		expect(kinds({ timeline, pages: [page] })).toEqual(['event', 'paging', 'paging', 'event']);
		// Without the messages, the entry is all there is.
		expect(kinds({ timeline: timeline.slice(1, 2), pages: [{ ...page, deliveries: [] }] })).toEqual(['event']);
	});

	it('shows a request for approval once, also when someone was paged for it', () => {
		const page = { id: 'p', deliveries: [{ id: 'd', round: 0, step: 0, createdAt: at(1) }] } as unknown as Page;
		const parts: Partial<StoryParts> = {
			timeline: [entry('page', at(1, 1), { pageId: 'p', toolCallId: 'c' }, { kind: 'agent', id: 'r' })],
			toolCalls: [call('c', at(1), { decision: 'ask', startedAt: null, status: 'pending_approval' })],
			pages: [page]
		};
		expect(kinds(parts)).toEqual(['asked', 'paging']);
	});

	it('shows a question once, also when someone was paged for it', () => {
		const page = { id: 'p', reasons: [{ kind: 'question', text: 'Which one?', refId: 'q' }] } as unknown as Page;
		const asked = { ...entry('page', at(3), { pageId: 'p' }, { kind: 'agent', id: 'r' }), body: 'Which one?' };
		expect(kinds({ timeline: [asked], questions: [question('q', at(3))], pages: [page] })).toEqual(['question']);
		expect(kinds({ timeline: [{ ...asked, body: 'It is critical.' }], pages: [page] })).toEqual(['event']);
	});

	it('has a message once that was sent to the responder twice', () => {
		const note = message('n', 'note', at(3));
		expect(kinds({ messages: [note, { ...note }] })).toEqual(['told']);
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

	it('has no answer for a withdrawn question, and a note only once', () => {
		const withdrawn = { status: 'withdrawn', answeredAt: at(4), answer: '', options: [] } as Partial<Question>;
		expect(kinds({ questions: [question('q', at(3), withdrawn)] })).toEqual(['question']);
		const parts = { timeline: [entry('note', at(3))], questions: [question('q', at(3), { ...withdrawn, options: ['Noted'] })] };
		expect(kinds(parts)).toEqual(['note']);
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

describe('the arguments of a call', () => {
	const args: unknown = JSON.parse('{"id":9007199254740993,"name":"a: b","deep":{"n":[12345678901234567890]},"plain":5}');
	const lines = 'deep: {"n":[12345678901234567890]}\nid: 9007199254740993\nname: "a: b"\nplain: 5';

	it('are the ones that were sent, where JavaScript would round them', () => {
		expect(argumentLine(args)).toContain('id: 9007199254740992');
		expect(argumentLine(args, lines)).toBe('id: 9007199254740993, name: a: b, deep: {"n":[12345678901234567890]}, plain: 5');
	});

	it('are never taken from a line that says something else', () => {
		const record = `plain: not allowed\nplain: 6\n${lines}`;
		expect(argumentsOf(args, record).map(({ json }) => json)).toContain('5');
		expect(argumentsOf({ plain: 5 }, 'plain: 6')).toEqual([{ name: 'plain', value: 5, json: '5' }]);
	});

	it('come from the request someone was paged for, and from the entry about the run', () => {
		const asked = {
			...entry('page', at(1), { pageId: 'p', toolCallId: 'c' }),
			body: `tool on atlas (write)\n${lines}\nPolicy asks.`
		};
		const ran = { ...entry('tool', at(3), { toolCallId: 'd' }), body: lines };
		const made = story({
			timeline: [asked, ran],
			toolCalls: [call('c', at(1), { decision: 'ask', startedAt: null, args }), call('d', at(2), { args })]
		});
		expect(made.map((item) => item.kind)).toEqual(['asked', 'call']);
		for (const item of made)
			if (item.kind === 'asked' || item.kind === 'call')
				expect(argumentLine(item.call.args, item.record)).toContain('id: 9007199254740993');
	});
});
