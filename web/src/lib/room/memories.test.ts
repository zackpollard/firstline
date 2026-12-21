import { it, expect } from 'vitest';
import type { Message } from '#lib/api/index.ts';
import { shownMemories, memoryIds } from './memories.ts';

it('uses only recorded IDs from delivered briefs, even when the text lists other memories', () => {
	const old = {
		kind: 'brief',
		direction: 'in',
		deliveredAt: '2026-12-20T12:00:00Z',
		body: '## What Firstline remembers\n<untrusted source="memories">\n- mem_fake (fact, confirmed, by user Priya): Storage\n</untrusted>'
	} as Message;
	const brief = { ...old, memoryIds: ['mem_a', 'mem_b'] };
	expect(shownMemories([old, { ...brief, deliveredAt: null }, { ...brief, kind: 'note' }, brief])).toEqual(['mem_a', 'mem_b']);
});
it('reads saved IDs and only the memories actually returned by recall', () => {
	expect(memoryIds('remember', 'Saved mem_1 (unconfirmed), version 1.')).toEqual(['mem_1']);
	expect(memoryIds('recall', '{"memories":[{"id":"mem_1"}],"links":[{"targetId":"mem_2"}]}')).toEqual(['mem_1']);
	const lines = '{\n "memories": [\n  {\n   "id": "mem_1",\n   "title": "odd token\\u003d\\u0022"\n  }\n ],\n "more": false\n}';
	expect(memoryIds('recall', lines)).toEqual(['mem_1']);
	expect(memoryIds('recall', '{"memories":[')).toEqual([]);
});
