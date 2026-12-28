import { compareTimes } from '#lib/format.ts';
import type { Message, Page, PageDelivery, Question, Room, RoomToolCall, TimelineEntry, Update } from '#lib/api/index.ts';

/** One thing that happened, told once, wherever the API keeps it. */
export type StoryItem = { id: string; at: string } & (
	| { kind: 'said'; message: Message } // the responder's own words
	| { kind: 'person'; message: Message } // someone writes to the responder
	| { kind: 'told'; message: Message } // Firstline tells the responder something
	| { kind: 'question'; question: Question }
	| { kind: 'answer'; question: Question }
	| { kind: 'asked'; call: RoomToolCall; record: string } // a tool call that needed a yes
	| { kind: 'call'; call: RoomToolCall; record: string } // a tool that ran, or wasn't allowed to
	| { kind: 'paging'; page: Page; deliveries: PageDelivery[] } // one round of messages to people
	| { kind: 'update'; update: Update } // what outsiders read
	| { kind: 'note'; entry: TimelineEntry }
	| { kind: 'event'; entry: TimelineEntry }
);

export type StoryFilter = 'all' | 'actions' | 'conversation' | 'public';

export interface StoryParts extends Pick<Room, 'messages' | 'toolCalls' | 'questions' | 'pages'> {
	timeline: readonly TimelineEntry[];
	updates: readonly Update[];
}

/** An entry this close to the thing it's about was written with it, and says nothing new. */
const TOGETHER_MS = 5_000;

/**
 * Merges everything the API knows about an incident into one story in time order.
 *
 * The timeline also mentions messages, tool calls, questions, pages and updates, which have their own
 * records with more in them. Those mentions are left out, except where they add something: who
 * decided, and that an update was corrected later. What the server wrote about a call goes along with it
 * as its `record`, because only that has every argument exactly as it was sent.
 */
export function buildStory({ timeline, messages, toolCalls, questions, pages, updates }: StoryParts): StoryItem[] {
	const known = {
		message: byId(messages),
		call: byId(toolCalls),
		question: byId(questions),
		update: byId(updates),
		page: byId(pages)
	};
	const items: StoryItem[] = [];
	const records = new Map<string, string>();

	for (const entry of timeline) {
		const at = entry.createdAt;
		const call = known.call.get(reference(entry, 'toolCallId'));
		const question = known.question.get(reference(entry, 'questionId'));
		const update = known.update.get(reference(entry, 'updateId'));
		if (call && (entry.kind === 'page' || entry.kind === 'tool'))
			records.set(call.id, `${records.get(call.id) ?? ''}\n${entry.body}`);
		const told =
			(entry.kind === 'message' && known.message.has(reference(entry, 'messageId'))) ||
			(entry.kind === 'tool' && call !== undefined) ||
			(entry.kind === 'approval' &&
				call !== undefined &&
				!suggests(call) &&
				entry.actor.kind !== 'user' &&
				together(at, call.requestedAt)) ||
			(entry.kind === 'page' && (call !== undefined || tellsOfSending(entry, known.page) || tellsOfQuestion(entry, known))) ||
			(entry.kind === 'question' && question !== undefined) ||
			(entry.kind === 'answer' && !!question?.answeredAt) ||
			(entry.kind === 'update' && update !== undefined && together(at, update.createdAt));
		if (!told) items.push({ kind: entry.kind === 'note' ? 'note' : 'event', id: entry.id, at, entry });
	}

	// A message that's sent to the responder again after a crash is the same message.
	for (const message of known.message.values()) {
		// An answer is told with its question. Without a reference only the same words at the same time are the same answer.
		const answers = (q: Question) =>
			message.refId ? q.id === message.refId : q.answer === message.body && together(q.answeredAt!, message.createdAt);
		if (message.kind === 'answer' && questions.some((q) => q.answeredAt && answers(q))) continue;
		const kind = message.direction === 'out' ? 'said' : message.kind === 'human' || message.kind === 'answer' ? 'person' : 'told';
		// A reminder the responder set itself is in the future until it's due.
		const at = compareTimes(message.deliverAfter, message.createdAt) > 0 ? message.deliverAfter : message.createdAt;
		if (message.kind === 'followup' && !message.deliveredAt) continue;
		items.push({ kind, id: message.id, at, message });
	}

	for (const question of questions) {
		// A note that waited for somebody to acknowledge it is on the timeline too.
		if (question.status === 'withdrawn' && question.options.length === 1 && question.options[0] === 'Noted') continue;
		items.push({ kind: 'question', id: question.id, at: question.createdAt, question });
		// A question that was withdrawn has the time of that there.
		if (question.answeredAt && question.status !== 'withdrawn')
			items.push({ kind: 'answer', id: `${question.id} answer`, at: question.answeredAt, question });
	}

	for (const call of toolCalls) {
		if (suggests(call)) continue; // The entry about it says what the rule would allow.
		const asked = call.decision === 'ask';
		const record = records.get(call.id) ?? '';
		if (asked) items.push({ kind: 'asked', id: call.id, at: call.requestedAt, call, record });
		if (!asked || call.startedAt) {
			items.push({ kind: 'call', id: asked ? `${call.id} run` : call.id, at: call.startedAt ?? call.requestedAt, call, record });
		}
	}

	for (const page of pages) {
		// The first messages can be a moment older than the entry that says why they were sent.
		const raised = timeline.find(
			(entry) => entry.kind === 'page' && reference(entry, 'pageId') === page.id && !('step' in fields(entry))
		)?.createdAt;
		for (const deliveries of rounds(page.deliveries ?? [])) {
			const first = deliveries[0]!;
			const early = raised && together(raised, first.createdAt) && compareTimes(first.createdAt, raised) < 0;
			const at = early ? raised : first.createdAt;
			items.push({ kind: 'paging', id: `${page.id} ${first.round} ${first.step}`, at, page, deliveries });
		}
	}

	for (const update of updates) items.push({ kind: 'update', id: update.id, at: update.createdAt, update });

	return items.sort((a, b) => compareTimes(a.at, b.at) || rank(a) - rank(b));
}

/** Whether an item belongs in a view. "All" leaves out what only repeats something else in it. */
export function shows(item: StoryItem, filter: StoryFilter): boolean {
	switch (filter) {
		case 'all':
			// What Firstline tells the responder is already here as events, and bookkeeping shows as its result.
			return item.kind !== 'told' && !(item.kind === 'call' && item.call.class === 'platform' && item.call.status !== 'failed');
		case 'actions':
			return item.kind === 'call' || item.kind === 'asked' || (item.kind === 'event' && item.entry.kind === 'approval');
		case 'conversation':
			return ['said', 'person', 'told', 'question', 'answer', 'note'].includes(item.kind);
		case 'public':
			return item.kind === 'update' || (item.kind === 'event' && item.entry.kind === 'update');
	}
}

/** Splits items into days in this browser's time zone, because an incident can go on for a while. */
export function byDay(items: readonly StoryItem[]): { day: string; at: string; items: StoryItem[] }[] {
	const days: { day: string; at: string; items: StoryItem[] }[] = [];
	for (const item of items) {
		const day = new Date(item.at).toDateString();
		const last = days.at(-1);
		if (last?.day === day) last.items.push(item);
		else days.push({ day, at: item.at, items: [item] });
	}
	return days;
}

/** The timeline keeps the original destination even when that incident is merged again. */
export function mergedInto(entry: TimelineEntry): number | undefined {
	const ref = fields(entry)['mergedInto'];
	if (entry.kind === 'resolved' && ref && typeof ref === 'object' && 'number' in ref && typeof ref.number === 'number')
		return ref.number;
	return undefined;
}

/** The ID that a timeline entry carries about something else, or an empty string. */
export function reference(entry: Pick<TimelineEntry, 'data'>, name: string): string {
	const value = fields(entry)[name];
	return typeof value === 'string' ? value : '';
}

const fields = ({ data }: Pick<TimelineEntry, 'data'>): Record<string, unknown> =>
	typeof data === 'object' && data !== null ? (data as Record<string, unknown>) : {};

/** "Someone is needed", with a question that the responder's own entry already has. */
function tellsOfQuestion(
	entry: TimelineEntry,
	known: { page: ReadonlyMap<string, Page>; question: ReadonlyMap<string, Question> }
): boolean {
	const { reasons = [] } = known.page.get(reference(entry, 'pageId')) ?? {};
	return reasons.some((r) => r.kind === 'question' && r.text === entry.body && known.question.has(r.refId ?? ''));
}

/** "Paged Tom (Pushover)", which the messages themselves tell too, along with the ones that failed. */
function tellsOfSending(entry: TimelineEntry, pages: ReadonlyMap<string, Page>): boolean {
	const { round, step } = fields(entry);
	const sent = pages.get(reference(entry, 'pageId'))?.deliveries;
	return step !== undefined && !!sent?.some((d) => d.round === round && d.step === step);
}

/**
 * The arguments of a call, each as JSON. JavaScript rounds numbers above 2^53, so 9007199254740993 would
 * turn into another one here. The server's record of the call has a line for each argument in the spelling
 * that was sent, and that one is taken as long as it's the same value.
 */
export function argumentsOf(args: unknown, record = ''): { name: string; value: unknown; json: string }[] {
	if (typeof args !== 'object' || args === null) return [];
	const lines = record.split('\n');
	return Object.entries(args).map(([name, value]) => {
		const json = JSON.stringify(value);
		const start = `${name}: `;
		const sent = lines.find((line) => line.startsWith(start) && parsesTo(json, line.slice(start.length)));
		return { name, value, json: sent?.slice(start.length) ?? json };
	});
}

function parsesTo(json: string, text: string): boolean {
	try {
		return JSON.stringify(JSON.parse(text)) === json;
	} catch {
		return false;
	}
}

/** The arguments of a call on one line: "container: photos-db, lines: 200". */
export function argumentLine(args: unknown, record?: string): string {
	return argumentsOf(args, record)
		.map(({ name, value, json }) => `${name}: ${typeof value === 'string' ? value : json}`)
		.join(', ');
}

/** Whether a call suggested a rule. One that was refused did nothing, and is told like any other call. */
export const suggests = (call: Pick<RoomToolCall, 'tool' | 'status'>) =>
	call.tool === 'suggest_rule' && call.status === 'succeeded';

const byId = <T extends { id: string }>(list: readonly T[]) => new Map(list.map((item) => [item.id, item]));

export const together = (a: string, b: string) => Math.abs(Date.parse(a) - Date.parse(b)) < TOGETHER_MS;

/** Everything sent in one step of one round was one attempt to reach people. */
function rounds(deliveries: readonly PageDelivery[]): PageDelivery[][] {
	const groups = Map.groupBy(
		deliveries.toSorted((a, b) => compareTimes(a.createdAt, b.createdAt)),
		(d) => `${d.round} ${d.step}`
	);
	return [...groups.values()];
}

/** Things can share a millisecond. Then causes go before what follows from them. */
function rank(item: StoryItem): number {
	if (item.kind === 'event') return item.entry.kind === 'opened' || item.entry.kind === 'reopened' ? 0 : 1;
	return { told: 2, person: 2, answer: 2, said: 3, note: 3, question: 4, asked: 4, call: 4, paging: 5, update: 6 }[item.kind];
}
