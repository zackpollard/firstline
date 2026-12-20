import { describe, expect, it } from 'vitest';
import { loginPath, safeNext } from './session.svelte.ts';

describe('where signing in leads', () => {
	it('remembers the page, and leaves the overview out', () => {
		expect(loginPath({ pathname: '/app/incidents/142', search: '?tab=room' })).toBe(
			'/app/login?next=%2Fapp%2Fincidents%2F142%3Ftab%3Droom'
		);
		expect(loginPath({ pathname: '/app/', search: '' })).toBe('/app/login');
	});

	it.each([
		['/app/incidents/142?a=b#c', '/app/incidents/142?a=b#c'],
		[null, '/app/'],
		['https://evil.example/app/', '/app/'],
		['//evil.example/app/', '/app/'],
		['/\\evil.example/app/', '/app/'],
		['/apple', '/app/'],
		['/app/../logout', '/app/'],
		['javascript:alert(1)', '/app/']
	])('goes from %s to %s', (next, path) => {
		expect(safeNext(next)).toBe(path);
	});
});
