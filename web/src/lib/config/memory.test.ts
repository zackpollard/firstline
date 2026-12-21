import { it, expect } from 'vitest';
import { sampleMemories } from '../../demo/memories.ts';
import { author, groups, lastUse, linksOf, relationName, difference, sameText } from './memory.ts';
const now = Date.parse('2026-12-20T12:00Z');
const list = sampleMemories((age) => new Date(now - age).toISOString());
it('names the responder, people and tokens and tells when a memory was used', () => {
	expect(author(list[0]!)).toBe('the responder');
	expect(author(list[2]!)).toBe('Priya');
	expect(author({ author: { kind: 'token' }, authorName: 'Atlas' })).toBe('Atlas (API token)');
	expect(lastUse(null, now)).toBe('Not used yet');
	expect(lastUse(list[3]!.lastUsedAt, now)).toBe('Last used 3 days ago');
});
it('puts outstanding memories first and newest writing first within each group', () => {
	const result = groups(list.toReversed());
	expect(result.map((g) => g.title)).toEqual(['Not confirmed yet', 'Confirmed', 'Retired']);
	expect(result.flatMap((g) => g.rows)).toEqual(list);
	expect(groups(Array.from({ length: 200 }, (_, i) => ({ ...list[0]!, id: String(i) })))[0]?.rows).toHaveLength(200);
});
it('combines words in the title and body with exact kind and component', () => {
	expect(groups(list, '  POSTGRES   free ', 'photos', 'cause')[0]?.rows).toEqual([list[0]]);
	expect(groups(list, 'quota', 'mail')).toEqual([]);
	expect(groups(list, 'quota', '', 'fix')).toEqual([]);
});
it('reads every relation in both directions', () => {
	const keys = ['contradicts', 'supersedes', 'explains', 'fixed_by', 'relates_to'] as const;
	expect(keys.map((k) => relationName(k))).toEqual(['Contradicts', 'Replaces', 'Explains', 'Fixed by', 'Related to']);
	expect(keys.map((k) => relationName(k, true))).toEqual([
		'Contradicted by',
		'Replaced by',
		'Explained by',
		'Fixes',
		'Related to'
	]);
});
it('removes only the relation that changed', () => {
	const a = { targetId: 'mem_a', relation: 'explains' } as const;
	expect(difference([a], [{ ...a, relation: 'contradicts' }])).toEqual([a]);
	expect(difference([a], [a])).toEqual([]);
});
it('reads a link from either end', () => {
	const links = [
		{ fromId: 'mem_a', targetId: 'mem_b', relation: 'contradicts' },
		{ fromId: 'mem_b', targetId: 'inc_1', relation: 'explains' }
	] as const;
	expect(linksOf('mem_a', links)).toEqual([{ relation: 'contradicts', incoming: false, other: 'mem_b' }]);
	expect(linksOf('mem_b', links)).toEqual([
		{ relation: 'contradicts', incoming: true, other: 'mem_a' },
		{ relation: 'explains', incoming: false, other: 'inc_1' }
	]);
});
it('takes a memory as unchanged until what it says changes', () => {
	const m = list[0]!;
	expect(sameText(m, { ...m, status: 'confirmed', confirmedAt: m.writtenAt, version: 2 })).toBe(true);
	const changes: Partial<typeof m>[] = [{ title: 'x' }, { body: 'x' }, { kind: 'fix' }, { components: [] }];
	for (const change of changes) expect(sameText(m, { ...m, ...change })).toBe(false);
});
