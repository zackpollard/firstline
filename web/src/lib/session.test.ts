import { describe, expect, it, vi } from 'vitest';
import { loginPath, safeNext } from './session.svelte.ts';

it('is over for whatever was still to be sent as soon as someone signs out', async () => {
	const goto = vi.fn(() => Promise.resolve());
	vi.resetModules();
	vi.doMock('$app/navigation', () => ({ goto }));
	vi.stubGlobal('fetch', () => Promise.resolve(Response.json({})));
	const { session } = await import('./session.svelte.ts');
	const { sameSession } = await import('./api/index.ts');
	await session.load(fetch);
	const stillSignedIn = sameSession();
	await session.load(fetch); // As on every page.
	expect(stillSignedIn()).toBe(true);
	let then = true;
	goto.mockImplementationOnce(() => Promise.resolve(void (then = stillSignedIn())));
	await session.signOut();
	expect(then).toBe(false); // Not only once the login page is there.
});

it('stays signed in until the page is really left for a new sign-in', async () => {
	vi.resetModules();
	vi.stubGlobal('fetch', () => Promise.resolve(Response.json({ user: { role: 'admin' } })));
	const assign = vi.fn(); // The browser asks about unsaved changes then, and somebody can stay.
	vi.stubGlobal('location', { pathname: '/app/runbooks/new', search: '', origin: 'https://firstline.example.com', assign });
	const { session } = await import('./session.svelte.ts');
	const { sameSession } = await import('./api/index.ts');
	const { live } = await import('./data/live.svelte.ts');
	const stop = vi.spyOn(live, 'stop');
	await session.load(fetch);
	const stillSignedIn = sameSession();
	session.signInAgain();
	expect(assign).toHaveBeenCalledWith('/app/login?next=%2Fapp%2Frunbooks%2Fnew');
	expect(stillSignedIn() && session.can('admin')).toBe(true);
	expect(stop).not.toHaveBeenCalled();
	vi.unstubAllGlobals();
});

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
