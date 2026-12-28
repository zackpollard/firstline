import type { Page, PageReason, Question, ToolCall, Waiting } from '#lib/api/index.ts';
import { compareTimes } from '#lib/format.ts';

/** One thing a person has to do. */
export type Need =
	| { kind: 'approval'; id: string; incidentId: string | null; at: string; call: ToolCall }
	| { kind: 'question'; id: string; incidentId: string; at: string; question: Question }
	| { kind: 'page'; id: string; incidentId: string; at: string; page: Page };

/** Everything one incident needs, most pressing first. */
export interface NeedGroup {
	incidentId: string | null;
	/** The page nobody has acknowledged, live or given up on. It's here even when the needs below explain it. */
	page: Page | undefined;
	needs: Need[];
}

/**
 * Groups what's waiting by incident, with the most pressing first: a page that everybody missed, urgent
 * pages, then the rest by age.
 *
 * An approval or question that needs an answer also raises a page. That's one thing to do, not two, so
 * a page only counts as a need when it has a reason that nothing else on the list covers.
 *
 * A quiet question isn't here. The incident is over or recovering, so it can wait until there's time. Neither is
 * a suggested rule, which nothing waits for at all.
 */
export function collectNeeds({ approvals, questions: asked, pages }: Omit<Waiting, 'suggestions'>): NeedGroup[] {
	const questions = asked.filter((question) => !question.quiet);
	const groups = new Map<string | null, NeedGroup>();
	const groupOf = (incidentId: string | null) => {
		const group = groups.get(incidentId) ?? { incidentId, page: undefined, needs: [] };
		groups.set(incidentId, group);
		return group;
	};

	for (const call of approvals) {
		groupOf(call.incidentId).needs.push({
			kind: 'approval',
			id: call.id,
			incidentId: call.incidentId,
			at: call.requestedAt,
			call
		});
	}
	for (const question of questions) {
		groupOf(question.incidentId).needs.push({
			kind: 'question',
			id: question.id,
			incidentId: question.incidentId,
			at: question.createdAt,
			question
		});
	}
	const listed = new Set([...approvals, ...questions].map((item) => item.id));
	for (const page of pages) {
		const group = groupOf(page.incidentId);
		group.page = page;
		const covered = page.reasons.length > 0 && page.reasons.every((reason) => reason.refId && listed.has(reason.refId));
		if (!covered) group.needs.push({ kind: 'page', id: page.id, incidentId: page.incidentId, at: page.createdAt, page });
	}

	const order = { page: 0, approval: 1, question: 2 };
	for (const group of groups.values()) {
		group.needs.sort((a, b) => order[a.kind] - order[b.kind] || compareTimes(a.at, b.at));
	}
	return [...groups.values()]
		.filter((group) => group.needs.length > 0)
		.sort((a, b) => pressing(b) - pressing(a) || compareTimes(oldest(a), oldest(b)));
}

function pressing({ page }: NeedGroup): number {
	if (!page) return 0;
	if (page.status === 'held') return 1;
	if (page.status === 'exhausted') return 4;
	return page.urgency === 'urgent' ? 3 : 2;
}

function oldest(group: NeedGroup): string {
	return group.needs.reduce((first, need) => (compareTimes(need.at, first) < 0 ? need.at : first), group.needs[0]!.at);
}

/**
 * Whether someone has already decided or answered one of the things a page was raised for. The page goes on for
 * the others, and its words alone would ask for this one again.
 */
export function settled(reason: PageReason, waiting: Omit<Waiting, 'suggestions'> | undefined): boolean {
	if (!waiting || !reason.refId || (reason.kind !== 'approval' && reason.kind !== 'question')) return false;
	return ![...waiting.approvals, ...waiting.questions].some((item) => item.id === reason.refId);
}

/**
 * An argument as the server compares it with a grant's pattern. JavaScript rounds large numbers, so give it
 * the JSON that was sent where that's known.
 */
export function argumentText(value: unknown, json = JSON.stringify(value)): string {
	if (typeof value === 'string') return value;
	// Each number is replaced by its place in this list while the rest is parsed and sorted.
	const numbers: string[] = [];
	const numbered = json.replace(/"(?:[^"\\]|\\.)*"|-?\d[\d.eE+-]*/g, (token) =>
		token.startsWith('"') ? token : String(numbers.push(token) - 1)
	);
	return canonical(JSON.parse(numbered), numbers);
}

export function escapePattern(text: string) {
	return text.replace(/[\\^$.*+?()[\]{}|]/g, '\\$&');
}

/** JSON with sorted keys and no spaces, which is how the server compares values that aren't text. */
function canonical(value: unknown, numbers: readonly string[]): string {
	if (typeof value === 'number') return numbers[value]!;
	if (Array.isArray(value)) return `[${value.map((item) => canonical(item, numbers)).join(',')}]`;
	if (typeof value === 'object' && value !== null) {
		const entries = Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1));
		return `{${entries.map(([k, v]) => `${JSON.stringify(k)}:${canonical(v, numbers)}`).join(',')}}`;
	}
	return JSON.stringify(value);
}
