import { expect, it } from 'vitest';
import { examples } from './examples.ts';

it('offers paths without copying sample values', () => {
	expect(examples('{"workers":[{"state":"private"},{"state":"other","jobs":2}],"odd.key":1}')).toEqual([
		'workers.*.state',
		'workers.*.jobs'
	]);
	expect(examples('not JSON')).toEqual([]);
	expect(examples('[{"name":"sample"}]')).toEqual(['*.name']);
});
