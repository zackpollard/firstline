import { expect, it } from 'vitest';
import type { ApiToken } from '#lib/api/index.ts';
import { tokensOf, tokensStop } from './tokens.ts';

const now = Date.parse('2026-12-20T12:00:00Z');
const token = (name: string, extra: Partial<ApiToken> = {}) =>
	({ name, createdBy: 'ada', expiresAt: null, ...extra }) as ApiToken;

it('counts the tokens that work now and end with the person who made them', () => {
	const all = [
		token('CI deploys'),
		token('Dashboard', { expiresAt: '2027-01-01T00:00:00Z' }),
		token('Lapsed', { expiresAt: '2026-12-01T00:00:00Z' }),
		token('Refused already', { blocked: 'The account that created this token is disabled.' }),
		token('From Grace', { createdBy: 'grace' })
	];
	const found = tokensOf({ id: 'ada' }, all, now);
	expect(tokensStop(found)).toBe('2 of their API tokens stop working: CI deploys and Dashboard.');
	expect(tokensStop(found.slice(0, 1))).toBe('One of their API tokens stops working: CI deploys.');
	expect(tokensStop([])).toBeUndefined();
});
