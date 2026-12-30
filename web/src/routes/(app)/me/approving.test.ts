import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import SigningHost from '#lib/shell/SigningHost.svelte';
import { session } from '#lib/session.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { fakePasskeys, signInToDemo } from '../../../test-helpers.ts';
import Passkeys from './Passkeys.svelte';

vi.mock('$app/navigation', async (original) => ({
	...(await original<object>()),
	refreshAll: () => session.load(fetch)
}));
vi.mock('qrcode', () => ({ toDataURL: async (link: string) => `data:,${link}` }));

let demo: Awaited<ReturnType<typeof signInToDemo>>;
let device: ReturnType<typeof fakePasskeys>;
const says = () => toast.list.map((it) => it.text);
const press = async (name: string) => (await screen.findByRole('button', { name })).click();
const keys = (userId: string) => demo.world.db.passkeys.filter((it) => it.userId === userId);
const person = (userId: string) => demo.world.db.users.find((it) => it.id === userId)!;

async function open(userId: string) {
	demo = await signInToDemo(userId);
	device = fakePasskeys();
	device.has(demo, userId);
	vi.spyOn(session, 'signInFor').mockReset().mockReturnValue(undefined);
	return show();
}
async function show() {
	await session.load(fetch);
	render(SigningHost);
	render(Passkeys, { user: session.user, onchanged: () => Promise.resolve() });
	await screen.findByRole('button', { name: /^Add a/ });
}

beforeEach(() => (toast.list = []));
afterEach(() => {
	cleanup();
	live.stop();
	demo.stop();
	device.stop();
	localStorage.clear();
});

describe('turning it on', () => {
	it('says what follows, asks for the passkey once, and shows that no phone was tried', async () => {
		await open('usr_priya');
		await press('Turn on');
		const dialog = within(await screen.findByRole('dialog'));
		dialog.getByText('Pages reach you on your phone. Try your passkey there first.');
		const code = await dialog.findByRole('img', { name: 'Scan to open your profile on your phone' });
		expect(code.getAttribute('src')).toBe('data:,http://localhost/app/me#passkeys');
		// One of hers is synced, and no chat of hers approves.
		expect(dialog.queryByText(/isn't synced/)).toBeNull();
		expect(dialog.queryByText(/disappears from your chats/)).toBeNull();
		dialog.getByRole('button', { name: 'Turn on anyway' }).click();
		await screen.findByText('On. Not tried on a phone yet.');
		expect(device.signed).toHaveLength(1);
		expect(person('usr_priya').signsApprovals).toBe(true);
		await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
	});

	it('names the chats that lose their button, and sends the link there', async () => {
		demo = await signInToDemo('usr_tom');
		const chat = demo.world.db.channels.find((it) => it.id === 'chn_tom_telegram')!;
		Object.assign(chat, { chatOptions: { approve: 'true' } });
		demo.world.db.passkeys.push({ ...keys('usr_priya')[1]!, id: 'pky_tom', userId: 'usr_tom', credential: btoa('tom') });
		device = fakePasskeys();
		device.has(demo, 'usr_tom');
		await show();
		await press('Turn on');
		const dialog = within(await screen.findByRole('dialog'));
		await dialog.findByText(/^Approve disappears from your chats: Telegram\. You can still deny there\.$/);
		dialog.getByText("“Security key” isn't synced. If you lose it, an admin has to help you. Add a second one.");
		dialog.getByRole('button', { name: 'Send the link to Telegram' }).click();
		await waitFor(() => expect(says()).toEqual(['Link sent through Telegram. Open it on your phone.']));
		// The phone did it meanwhile.
		demo.world.patch(demo.world.db.passkeys, 'pky_tom', { phoneUsedAt: demo.world.now() });
		demo.world.publish('settings.changed');
		await dialog.findByText('Your passkey works on your phone.');
		dialog.getByRole('button', { name: 'Turn on' });
	});

	it('shows no code to a phone, which has only the way from a chat to try', async () => {
		vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(
			'Mozilla/5.0 (Linux; Android 16) Chrome/143.0.0.0 Mobile Safari/537.36'
		);
		await open('usr_priya');
		await press('Turn on');
		const dialog = within(await screen.findByRole('dialog'));
		expect(dialog.queryByText(/^Pages reach you/)).toBeNull();
		dialog.getByRole('button', { name: 'Turn on' }).click();
		await screen.findByText('On');
		vi.restoreAllMocks();
	});

	it('does nothing when the passkey is not used', async () => {
		await open('usr_priya');
		device.says = new DOMException('The operation either timed out or was not allowed.', 'NotAllowedError');
		await press('Turn on');
		await press('Turn on anyway');
		const asked = within(await screen.findByRole('alertdialog'));
		asked.getByText(/Ask for your passkey before you approve: on/);
		await asked.findByText("That didn't work. Try again.");
		asked.getByRole('button', { name: 'Cancel' }).click();
		await waitFor(() => expect(says()).toEqual(["Nothing was changed, because you didn't confirm it with your passkey."]));
		expect(person('usr_priya').signsApprovals).toBeFalsy();
	});
});

it('is turned off with the passkey, not with a recent sign-in', async () => {
	await open('usr_jonah');
	await screen.findByText('On');
	await press('Turn off');
	await screen.findByRole('button', { name: 'Turn on' });
	expect(device.signed).toHaveLength(1);
	expect(person('usr_jonah').signsApprovals).toBe(false);
	expect(session.signInFor).not.toHaveBeenCalled();
});

it('says so when it was turned off on another device', async () => {
	await open('usr_jonah');
	await screen.findByRole('button', { name: 'Turn off' });
	demo.world.patch(demo.world.db.users, 'usr_jonah', { signsApprovals: false });
	demo.world.publish('settings.changed', null, 'usr_jonah');
	await screen.findByRole('button', { name: 'Turn on' });
});

it('says why it is off after the address has changed, and lets a recent sign-in turn it off', async () => {
	await open('usr_priya');
	cleanup();
	demo.world.db.passkeys = keys('usr_priya').filter((it) => it.domain !== 'localhost');
	demo.world.patch(demo.world.db.users, 'usr_priya', { signsApprovals: true });
	await show();
	await screen.findByText(/^Off, because your passkeys belong to/);
	expect(screen.queryByRole('button', { name: 'Try my passkey' })).toBeNull();
	await press('Turn off');
	await waitFor(() => expect(person('usr_priya').signsApprovals).toBe(false));
	expect(device.signed).toHaveLength(0);
	// Nobody with neither a passkey nor a switch needs to read about it.
	await waitFor(() => expect(screen.queryByText('Ask for my passkey before I approve')).toBeNull());
});

it('tries the passkey and changes nothing', async () => {
	await open('usr_priya');
	await press('Try my passkey');
	await waitFor(() => expect(says()).toEqual(['Your passkey works here.']));
	expect(device.signed).toHaveLength(1);
	expect(person('usr_priya').signsApprovals).toBeFalsy();
});
