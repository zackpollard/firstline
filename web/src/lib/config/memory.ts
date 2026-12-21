import type { Memory, MemoryLink, MemoryTarget } from '#lib/api/index.ts';
import { visible, relativeTime } from '#lib/format.ts';
export const kinds = { fact: 'Fact', cause: 'Cause', fix: 'Fix', caution: 'Caution' };
export const kindHelp: Record<Memory['kind'], string> = {
	fact: 'How something is set up',
	cause: 'What caused a symptom',
	fix: 'What worked or failed',
	caution: 'What to avoid, and why'
};
export const kindOptions = Object.entries(kinds).map(([value, label]) => ({ value, label }));
export const relations = {
	contradicts: ['Contradicts', 'Contradicted by'],
	supersedes: ['Replaces', 'Replaced by'],
	explains: ['Explains', 'Explained by'],
	fixed_by: ['Fixed by', 'Fixes'],
	relates_to: ['Related to', 'Related to']
};
export function relationName(relation: MemoryTarget['relation'], incoming = false) {
	return relations[relation][incoming ? 1 : 0]!;
}
export function author(m: Pick<Memory, 'author' | 'authorName'>) {
	return m.author.kind === 'agent' ? 'the responder' : visible(m.authorName) + (m.author.kind === 'token' ? ' (API token)' : '');
}
export function lastUse(at: string | null, now: number) {
	return at ? 'Last used ' + relativeTime(at, now) : 'Not used yet';
}
export function groups(list: Memory[], words = '', component = '', kind = '') {
	const terms = words.toLowerCase().split(/\s+/).filter(Boolean);
	const matches = list.filter(
		(m) =>
			(!component || m.components.includes(component)) &&
			(!kind || kind === m.kind) &&
			terms.every((term) => (m.title + ' ' + m.body).toLowerCase().includes(term))
	);
	return (['unconfirmed', 'confirmed', 'retired'] as const)
		.map((status, i) => ({
			status,
			title: ['Not confirmed yet', 'Confirmed', 'Retired'][i]!,
			rows: matches
				.filter((m) => m.status === status)
				.sort((a, b) => Date.parse(b.writtenAt) - Date.parse(a.writtenAt) || b.id.localeCompare(a.id))
		}))
		.filter((g) => g.rows.length);
}
/** The links of one memory, whichever side made them. */
export function linksOf(id: string, links: readonly MemoryLink[]) {
	return links
		.filter((l) => l.fromId === id || l.targetId === id)
		.map((l) => ({ relation: l.relation, incoming: l.fromId !== id, other: l.fromId === id ? l.targetId : l.fromId }));
}
/** Whether two versions say the same thing. Confirming a memory or linking it leaves what it says as it was. */
export function sameText(a: Memory, b: Memory) {
	const text = (m: Memory) => JSON.stringify([m.title, m.body, m.kind, m.components]);
	return text(a) === text(b);
}
export function difference(a: MemoryTarget[], b: MemoryTarget[]) {
	return a.filter((l) => !b.some((r) => r.relation === l.relation && r.targetId === l.targetId));
}
