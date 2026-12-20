import { readFileSync } from 'node:fs';
import { expect, it } from 'vitest';
import { eventTypes, matches } from './events.ts';

it('lists the same event types as the server', () => {
	const source = readFileSync('../internal/core/events.go', 'utf8');
	const onServer = [...source.matchAll(/^\s+Event\w+\s+= "([^"]+)"/gm)].map((match) => match[1]);
	expect(onServer.length).toBeGreaterThan(0);
	expect([...eventTypes].sort()).toEqual(onServer.sort());
});

it('matches single types and families, but not families that only start the same', () => {
	const event = { seq: 1, type: 'components.changed' } as const;
	expect(matches(event, ['components.changed'])).toBe(true);
	expect(matches(event, ['components.*'])).toBe(true);
	expect(matches(event, ['component.*', 'incident.*'])).toBe(false);
});
