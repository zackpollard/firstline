import type { Page, Question, ToolCall, Waiting } from '#lib/api/index.ts';
import { compareTimes } from '#lib/format.ts';

/** One thing a person has to do. */
export type Need =
	| { kind: 'approval'; id: string; incidentId: string | null; at: string; call: ToolCall }
	| { kind: 'question'; id: string; incidentId: string; at: string; question: Question }
	| { kind: 'page'; id: string; incidentId: string; at: string; page: Page };

/** Everything one incident needs, most pressing first. */
export interface NeedGroup {
	incidentId: string | null;
	/** The live page, if someone is being paged. It's here even when the needs below explain it. */
	page: Page | undefined;
	needs: Need[];
}

/**
 * Groups what's waiting by incident, with the most pressing first: urgent pages, then the rest by age.
 *
 * An approval or question that needs an answer also raises a page. That's one thing to do, not two, so
 * a page only counts as a need when it has a reason that nothing else on the list covers.
 */
export function collectNeeds({ approvals, questions, pages }: Waiting): NeedGroup[] {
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
	return page.urgency === 'urgent' ? 3 : 2;
}

function oldest(group: NeedGroup): string {
	return group.needs.reduce((first, need) => (compareTimes(need.at, first) < 0 ? need.at : first), group.needs[0]!.at);
}

/**
 * A grant that allows exactly this call again, as a pattern for every argument. Everything is
 * escaped, so an argument can't widen it.
 */
export function exactGrant(args: unknown): Record<string, string> {
	if (typeof args !== 'object' || args === null) return {};
	return Object.fromEntries(Object.entries(args).map(([name, value]) => [name, escapePattern(argumentText(value))]));
}

/** An argument as the server compares it with a grant's pattern. */
export function argumentText(value: unknown): string {
	return typeof value === 'string' ? value : canonical(value);
}

export function escapePattern(text: string) {
	return text.replace(/[\\^$.*+?()[\]{}|]/g, '\\$&');
}

/** JSON with sorted keys and no spaces, which is how the server compares values that aren't text. */
function canonical(value: unknown): string {
	if (Array.isArray(value)) return `[${value.map(canonical).join(',')}]`;
	if (typeof value === 'object' && value !== null) {
		const entries = Object.entries(value).sort(([a], [b]) => (a < b ? -1 : 1));
		return `{${entries.map(([k, v]) => `${JSON.stringify(k)}:${canonical(v)}`).join(',')}}`;
	}
	return JSON.stringify(value);
}
