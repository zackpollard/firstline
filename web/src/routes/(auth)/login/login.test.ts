import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { PASSWORD } from '#demo/operations.ts';
import { createDemo } from '#demo/server.ts';
import { toast } from '#lib/ui/index.ts';
import { fakePasskeys } from '../../../test-helpers.ts';

const goto = vi.hoisted(() => vi.fn(() => Promise.resolve()));
const page = vi.hoisted(() => ({ url: new URL('http://localhost/app/login') }));
vi.mock('$app/navigation', async (original) => ({ ...(await original<object>()), goto }));
vi.mock('$app/state', () => ({ page }));
const { default: Login } = await import('./+page.svelte');

const options = {
	...{ setupNeeded: false, password: true, oidc: true, oidcName: 'Authentik' },
	...{ passkeyAddress: location.origin, passkeys: false }
};
let demo: ReturnType<typeof createDemo>;
beforeEach(() => {
	demo = createDemo();
	vi.stubGlobal('fetch', (request: Request) => demo.fetch(request));
});
afterEach(() => {
	cleanup();
	demo.stop();
	goto.mockClear();
	toast.list = [];
	localStorage.clear();
});

it.each(['/app/incidents/142#needs', '/app/incidents/143#change-tcl_1'])('goes on to %s', async (next) => {
	page.url = new URL(`http://localhost/app/login?${new URLSearchParams({ next })}`);
	render(Login, { data: { options } });
	// The server sends people there after single sign-on.
	const sso = new URL(screen.getByRole('link', { name: 'Continue with Authentik' }).getAttribute('href')!, location.origin);
	expect(sso.searchParams.get('next')).toBe(next);

	const { email } = demo.world.db.users[0]!;
	await fireEvent.input(screen.getByLabelText('Email'), { target: { value: email } });
	await fireEvent.input(screen.getByLabelText('Password'), { target: { value: PASSWORD } });
	await fireEvent.click(screen.getByRole('button', { name: 'Sign in' }));
	await waitFor(() => expect(goto).toHaveBeenCalledWith(next, { replace: true }));
});

describe('for somebody who is signed in already', () => {
	const next = '/app/settings/people#add';
	const at = (more: object = {}) => {
		page.url = new URL(`http://localhost/app/login?${new URLSearchParams({ next, again: '1', ...more })}`);
		render(Login, { data: { options } });
	};

	it('says why, has the provider ask, and lets them go back', () => {
		at();
		screen.getByRole('heading', { name: 'Sign in again to do this' });
		const sso = new URL(screen.getByRole('link', { name: 'Continue with Authentik' }).getAttribute('href')!, location.origin);
		expect(Object.fromEntries(sso.searchParams)).toEqual({ next, again: '1' });
		// Not to the form, which would only be refused.
		expect(screen.getByRole('link', { name: 'Go back without signing in' }).getAttribute('href')).toBe('/app/settings/people');
	});

	it.each([
		['unasked', /^Your provider let you through without asking\./],
		['recent', /^Your account isn't linked yet\./]
	])('explains “%s”', (error, words) => {
		at({ error });
		screen.getByText(words);
	});
});

it('asks nobody else to have the provider ask', () => {
	page.url = new URL('http://localhost/app/login');
	render(Login, { data: { options } });
	screen.getByRole('heading', { name: 'Sign in to Firstline' });
	expect(screen.getByRole('link', { name: 'Continue with Authentik' }).getAttribute('href')).not.toContain('again');
	expect(screen.queryByRole('link', { name: /^Go back/ })).toBeNull();
});

describe('with a passkey', () => {
	const next = '/app/incidents/142#needs';
	const USED = 'firstline-passkey';
	let device: ReturnType<typeof fakePasskeys>;
	beforeEach(() => {
		page.url = new URL(`http://localhost/app/login?${new URLSearchParams({ next })}`);
		device = fakePasskeys();
		const { userId, credential } = demo.world.db.passkeys[0]!;
		const bytes = (text: string) => Uint8Array.from(text, (c) => c.charCodeAt(0));
		device.keys.push({ id: bytes(atob(credential)), owner: bytes(userId) });
	});
	afterEach(() => device.stop());
	const open = (more: Partial<typeof options> = {}) =>
		render(Login, { data: { options: { ...options, passkeys: true, ...more } } });
	/** What can be pressed to sign in, from the top. */
	const ways = () =>
		[...document.querySelectorAll('button, a')]
			.map((it) => it.textContent.trim())
			.filter((it) => /assword|with|passkey|in$/.test(it));

	it('shows nothing about them until somebody has one', () => {
		localStorage.setItem(USED, 'used');
		open({ passkeys: false });
		expect(document.body.textContent).not.toMatch(/passkey/i);
	});

	it('comes last where it was never used, and first where it was', () => {
		open();
		expect(ways()).toEqual(['Continue with Authentik', 'Sign in', 'Sign in with a passkey']);
		cleanup();
		localStorage.setItem(USED, 'used');
		open();
		expect(ways()).toEqual(['Use a passkey', 'Continue with Authentik', 'Sign in']);
	});

	it('goes on to where they wanted, and remembers it', async () => {
		open();
		screen.getByRole('button', { name: 'Sign in with a passkey' }).click();
		await waitFor(() => expect(goto).toHaveBeenCalledWith(next, { replace: true }));
		expect(localStorage.getItem(USED)).toBe('used');
		expect(toast.list).toEqual([]);
	});

	it('suggests one on this computer after a phone was used, once', async () => {
		device.attachment = 'cross-platform';
		for (const shown of [1, 0]) {
			toast.list = [];
			goto.mockClear();
			open();
			screen.getByRole('button', { name: /passkey$/ }).click();
			await waitFor(() => expect(goto).toHaveBeenCalled());
			await new Promise((resolve) => setTimeout(resolve, 20));
			expect(toast.list).toHaveLength(shown);
			cleanup();
		}
	});

	it('says what else to do when it does not work', async () => {
		device.says = new DOMException('The operation either timed out or was not allowed.', 'NotAllowedError');
		open();
		screen.getByRole('button', { name: 'Sign in with a passkey' }).click();
		await screen.findByText("That didn't work. Try again, or sign in another way.");
		screen.getByText('No passkey on this device?');
		expect(goto).not.toHaveBeenCalled();
		expect(localStorage.getItem(USED)).toBeNull();
	});

	it('says what the server says about one that was removed', async () => {
		demo.world.db.passkeys = [];
		open();
		screen.getByRole('button', { name: 'Sign in with a passkey' }).click();
		await screen.findByText(/^This passkey doesn't sign anybody in here/);
	});

	it('offers nothing at an address where none works', () => {
		open({ passkeyAddress: 'https://firstline.example.com' });
		expect(screen.queryByRole('button', { name: /passkey/ })).toBeNull();
		const link = screen.getByRole('link', { name: 'https://firstline.example.com' });
		// It's the same page there, with where to go afterwards.
		expect(link.getAttribute('href')).toBe(`https://firstline.example.com${location.pathname}`);
	});

	it('offers nothing in the browser of a chat app', () => {
		device.stop();
		vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(
			'Mozilla/5.0 (iPhone; CPU iPhone OS 26_1 like Mac OS X) Mobile/15E148'
		);
		open();
		expect(screen.queryByRole('button', { name: /passkey/ })).toBeNull();
		screen.getByText(/chat app's own browser. Open this page in yours/);
		screen.getByRole('button', { name: 'Copy the address' });
	});
});
