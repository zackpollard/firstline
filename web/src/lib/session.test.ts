import { describe, expect, it, onTestFinished, vi } from 'vitest';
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

it('knows how recent the sign-in is, and goes to sign in again for something on this page', async () => {
	const goto = vi.fn(() => Promise.resolve());
	vi.resetModules();
	vi.doMock('$app/navigation', () => ({ goto }));
	let freshUntil: string | undefined;
	vi.stubGlobal('fetch', () => Promise.resolve(Response.json({ freshUntil })));
	const { session } = await import('./session.svelte.ts');
	// One that's nearly too old would only last until the form is filled in.
	for (const [minutes, fresh] of [
		[-1, false],
		[1, false],
		[3, true],
		[undefined, false]
	] as const) {
		// prettier-ignore
		freshUntil = minutes && new Date(Date.now() + minutes * 60_000).toISOString();
		await session.load(fetch);
		expect(session.fresh).toBe(fresh);
	}
	// A clock that's an hour ahead would otherwise send them to sign in for ever, and one that's behind to nowhere.
	for (const [off, fresh] of [
		[-60, true],
		[5, false]
	] as const) {
		const now = Date.now() + off * 60_000;
		freshUntil = new Date(now + (off < 0 ? 10 : -4) * 60_000).toISOString();
		vi.stubGlobal('fetch', () =>
			Promise.resolve(Response.json({ freshUntil }, { headers: { Date: new Date(now).toUTCString() } }))
		);
		await session.load(fetch);
		expect(session.fresh).toBe(fresh);
	}
	session.signInFor('#add');
	expect(goto).toHaveBeenCalledWith('/app/login?next=%2Fapp%2F%23add&again=1');
});

it('stays signed in until the page is really left for a new sign-in', async () => {
	vi.resetModules();
	vi.stubGlobal('fetch', () => Promise.resolve(Response.json({ user: { role: 'admin' } })));
	const assign = vi.fn(); // The browser asks about unsaved changes then, and somebody can stay.
	vi.stubGlobal('location', {
		pathname: '/app/runbooks/new',
		search: '',
		hash: '',
		origin: 'https://firstline.example.com',
		assign
	});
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

	it('remembers the place on the page that a message linked to', () => {
		onTestFinished(() => history.replaceState(null, '', '/app/'));
		for (const place of ['#needs', '#change-tcl_1']) {
			history.replaceState(null, '', `/app/incidents/142${place}`);
			// What a load function gets has no hash to read.
			const path = loginPath({ pathname: '/app/incidents/142', search: '' });
			expect(new URL(path, location.origin).searchParams.get('next')).toBe(`/app/incidents/142${place}`);
			expect(loginPath({ pathname: '/app/incidents/9', search: '' })).toBe('/app/login?next=%2Fapp%2Fincidents%2F9');
		}
	});

	it('remembers what somebody has to sign in again for', () => {
		onTestFinished(() => history.replaceState(null, '', '/app/'));
		history.replaceState(null, '', '/app/me#elsewhere');
		for (const [place, next] of [
			['#password', '/app/me#password'],
			['', '/app/me']
		] as const) {
			const { searchParams } = new URL(loginPath(location, place), location.origin);
			expect([searchParams.get('next'), searchParams.get('again')]).toEqual([next, '1']);
		}
		expect(loginPath({ pathname: '/app/', search: '' }, '')).toBe('/app/login?again=1');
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
