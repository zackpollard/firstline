import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { confirmation } from '#lib/ui/confirm.svelte.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { toast } from '#lib/ui/index.ts';
import { session } from '#lib/session.svelte.ts';
import { fakePasskeys, signInToDemo } from '../../../test-helpers.ts';
import Passkeys from './Passkeys.svelte';

const { page, goto } = vi.hoisted(() => ({
	page: { params: {}, url: new URL('http://localhost/app/me') },
	goto: vi.fn(() => Promise.resolve())
}));
vi.mock('$app/state', () => ({ page }));
vi.mock('$app/navigation', async (original) => ({ ...(await original<object>()), goto, refreshAll: () => session.load(fetch) }));

let demo: Awaited<ReturnType<typeof signInToDemo>>;
let device: ReturnType<typeof fakePasskeys>;
const signal = vi.fn(() => Promise.resolve());
const onchanged = vi.fn(() => Promise.resolve());
const keys = () => demo.world.db.passkeys.filter((k) => k.userId === 'usr_priya');

/** The section of somebody whose sign-in is this old. */
async function open({ minutes = 0, hash = '', user = {} } = {}) {
	demo.world.signedInAt = Date.now() - minutes * 60_000;
	await session.load(fetch);
	Object.assign(session.user, user);
	page.url = new URL(`http://localhost/app/me${hash}`);
	vi.spyOn(session, 'signInFor').mockReset().mockReturnValue(undefined);
	render(ConfirmHost);
	render(Passkeys, { user: { ...session.user }, onchanged });
	await screen.findByRole('button', { name: /^Add a/ });
}
const press = async (name: string | RegExp) => (await screen.findByRole('button', { name })).click();

beforeEach(async () => {
	demo = await signInToDemo();
	device = fakePasskeys({ signalAllAcceptedCredentials: signal });
});
afterEach(() => {
	confirmation.settle(confirmation.current, false);
	cleanup();
	for (const mock of [goto, signal, onchanged]) mock.mockClear();
	toast.list = [];
	live.stop();
	demo.stop();
	device.stop();
	localStorage.clear();
});

describe('adding one', () => {
	it('tells the device whose it is, and what there is already', async () => {
		await open();
		await press('Add another passkey');
		await waitFor(() => expect(keys()).toHaveLength(4));
		const [asked] = device.asked;
		expect(new TextDecoder().decode(asked!.user.id)).toBe('usr_priya');
		expect(asked!.rp.id).toBe('localhost');
		expect(asked!.excludeCredentials).toHaveLength(2); // Without the one for the old address.
		expect(asked!.authenticatorSelection).toMatchObject({ residentKey: 'required', userVerification: 'required' });
		expect(asked!.pubKeyCredParams.map((p) => p.alg)).toEqual([-7, -257]);
		expect(localStorage.getItem('firstline-passkey')).toBe('used');
		await screen.findByText(keys().at(-1)!.name);
	});

	it.each([
		[['hybrid', 'internal'], 'Phone'],
		[['usb', 'nfc'], 'Security key']
	])('calls one from another device by what it is: %s', async (transports, name) => {
		Object.assign(device, { attachment: 'cross-platform', transports });
		await open();
		await press('Add another passkey');
		await waitFor(() => expect(keys().at(-1)!.name).toBe(name));
	});

	it('makes none for the wrong person after somebody else signed in with this browser', async () => {
		await open();
		cleanup();
		// The page is still theirs, and the cookie is somebody else's by now.
		render(Passkeys, { user: demo.world.db.users.find((it) => it.id === 'usr_jonah')!, onchanged });
		const before = demo.world.db.passkeys.length;
		await press('Add another passkey');
		await screen.findByText(/Somebody else signed in/);
		expect(device.asked).toHaveLength(0);
		expect(demo.world.db.passkeys).toHaveLength(before);
	});

	it('asks to sign in again first, also when the time is up only at the server', async () => {
		await open({ minutes: 11 });
		await press('Add another passkey');
		await waitFor(() => expect(session.signInFor).toHaveBeenCalledExactlyOnceWith('#passkeys'));
		cleanup();
		await open();
		demo.world.signedInAt = Date.now() - 11 * 60_000;
		await press('Add another passkey');
		await waitFor(() => expect(session.signInFor).toHaveBeenCalledExactlyOnceWith('#passkeys'));
		expect(device.asked).toHaveLength(0);
	});

	it('says why it did not work', async () => {
		device.says = new DOMException('The operation either timed out or was not allowed.', 'NotAllowedError');
		await open();
		await press('Add another passkey');
		await screen.findByText('No passkey was added. Try again, or use another device or browser.');
		device.says = new DOMException('It has one.', 'InvalidStateError');
		await press('Add another passkey');
		await screen.findByText('There is a passkey of yours on this device already.');
		expect(keys()).toHaveLength(3);
	});
});

describe('the list', () => {
	it('says about each whether it is synced, and which ones are of no use', async () => {
		await open();
		const about = (name: string) => screen.getByText(name).closest('li')!.textContent;
		expect(about('Chrome on Android')).toMatch(/Synced by your password manager, added .*, last used/);
		expect(about('Security key')).toMatch(/Not synced, added .*, never used/);
		expect(about('Safari on Mac')).toContain("Made for old.harbourlane.example. Doesn't work here.");
	});

	it('renames one', async () => {
		await open();
		await press('Rename Security key');
		await fireEvent.input(await screen.findByLabelText('Name'), { target: { value: 'Spare key' } });
		await press('Rename');
		await waitFor(() => expect(keys()[1]!.name).toBe('Spare key'));
	});
});

describe('removing one', () => {
	const question = async () => within(await screen.findByRole('alertdialog'));

	it('says what follows, and tells the browser which ones are left', async () => {
		await open();
		await press('Remove Security key');
		const asked = await question();
		asked.getByText(/^All your other browsers are signed out too/);
		expect(asked.queryByText(/only way/)).toBeNull();
		asked.getByRole('button', { name: 'Remove passkey' }).click();
		await waitFor(() => expect(signal).toHaveBeenCalledOnce());
		expect(keys().map((k) => k.name)).toEqual(['Chrome on Android', 'Safari on Mac']);
		expect(signal).toHaveBeenCalledWith(expect.objectContaining({ allAcceptedCredentialIds: [expect.any(String)] }));
		expect(onchanged).toHaveBeenCalled();
	});

	it('tells the browser nothing when the list did not load, because it would delete what is missing', async () => {
		await open();
		await press('Remove Security key');
		const asked = await question();
		const before = fetch;
		vi.stubGlobal('fetch', (input: Request) =>
			input.method === 'GET' && input.url.endsWith('/me/passkeys')
				? Promise.resolve(new Response('no', { status: 502 }))
				: before(input)
		);
		asked.getByRole('button', { name: 'Remove passkey' }).click();
		await waitFor(() => expect(keys()).toHaveLength(2));
		await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull());
		expect(signal).not.toHaveBeenCalled();
	});

	it.each([
		[{ hasPassword: false, ssoLinked: false }, /^It's the only way you have to sign in/],
		[{ hasPassword: false, ssoLinked: true }, /^After that you can only sign in with Harbour Lane/]
	])('warns when little is left to sign in with', async (user, words) => {
		demo.world.db.passkeys = keys().filter((k) => k.name !== 'Security key');
		await open({ user });
		await press('Remove Chrome on Android');
		(await question()).getByText(words);
	});

	it('keeps the last one that approvals need', async () => {
		demo.world.db.passkeys = keys().filter((k) => k.name !== 'Security key');
		demo.world.patch(demo.world.db.users, 'usr_priya', { signsApprovals: true });
		await open({ minutes: 11 });
		await press('Remove Chrome on Android');
		await waitFor(() =>
			expect(toast.list.map((it) => it.text)).toEqual([expect.stringMatching(/^Turn off “Ask for my passkey/)])
		);
		expect(screen.queryByRole('alertdialog')).toBeNull();
		// The one for the old address is no use, and nobody has to sign in again who confirms with a passkey.
		await press('Remove Safari on Mac');
		await question();
		expect(session.signInFor).not.toHaveBeenCalled();
	});

	it('comes back to the question after signing in again, and does nothing by itself', async () => {
		await open({ minutes: 11 });
		await press('Remove Security key');
		const { id } = keys()[1]!;
		expect(session.signInFor).toHaveBeenCalledExactlyOnceWith(`#remove-${id}`);
		expect(screen.queryByRole('alertdialog')).toBeNull();
		cleanup();
		await open({ hash: `#remove-${id}` });
		(await question()).getByText('Remove the passkey “Security key”?');
		expect(goto).toHaveBeenCalledWith('/app/me', { replace: true, shallow: true });
		expect(keys()).toHaveLength(3);
	});
});

it('warns somebody who depends on the provider, until they have one', async () => {
	const down = "If Harbour Lane is down you can't sign in. Add a passkey now.";
	const user = { hasPassword: false, ssoLinked: true };
	await open({ user });
	expect(screen.queryByText(down)).toBeNull();
	cleanup();
	// The one for the old address is no help.
	demo.world.db.passkeys = keys().filter((k) => k.name === 'Safari on Mac');
	await open({ user });
	screen.getByText(down);
});

describe('at an address where none works', () => {
	const at = async (passkeyAddress: string) => {
		const before = fetch;
		vi.stubGlobal('fetch', async (input: Request) => {
			const response = await before(input);
			if (!input.url.endsWith('/auth/options')) return response;
			return Response.json({ ...((await response.json()) as object), passkeyAddress });
		});
		await session.load(fetch);
		render(Passkeys, { user: { ...session.user, hasPassword: false, ssoLinked: true }, onchanged });
		return screen.findByText(/^Passkeys (need|only)/);
	};

	it('says which one it is', async () => {
		const words = await at('https://firstline.example.com');
		expect(words.textContent.trim()).toBe('Passkeys only work at https://firstline.example.com.');
		// What there is can still go, for example after the address has changed.
		expect((await screen.findAllByRole('button')).map((b) => b.textContent.trim())).not.toContain('Add another passkey');
		screen.getByRole('button', { name: 'Remove Security key' });
	});

	it.each(['', 'http://localhost:8080'])('says what it takes when the setting is “%s”', async (address) => {
		const words = await at(address);
		expect(words.textContent.replace(/\s+/g, ' ')).toContain(
			"Passkeys need an https address with a name, such as https://firstline.example.com. You're at http://localhost."
		);
		expect(within(words).getByRole('link').getAttribute('href')).toMatch(/configuration\.md#passkeys$/);
		expect(screen.queryByText(/is down you can't sign in/)).toBeNull();
	});
});
