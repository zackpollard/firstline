import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { live, shared } from '#lib/data/index.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { toast } from '#lib/ui/index.ts';
import { session } from '#lib/session.svelte.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import SignIn from '../../me/SignIn.svelte';
import People from './+page.svelte';

const { page, goto } = vi.hoisted(() => ({
	page: { params: {}, url: new URL('http://localhost/app/settings/people') },
	goto: vi.fn(() => Promise.resolve())
}));
vi.mock('$app/state', () => ({ page }));
vi.mock('$app/navigation', async (original) => ({ ...(await original<object>()), goto }));

const MIN = 60_000;
let demo: Awaited<ReturnType<typeof signInToDemo>>;
/** Signs in as somebody whose sign-in is this old, and opens the page at an address with `hash`. */
async function open(minutes: number, hash = '', who?: string) {
	demo = await signInToDemo(who);
	demo.world.signedInAt = Date.now() - minutes * MIN;
	await session.load(fetch);
	page.url = new URL(`http://localhost/app/settings/people${hash}`);
	history.replaceState(null, '', '/app/settings/people');
	vi.spyOn(session, 'signInFor').mockReset();
	render(ConfirmHost);
	render(People);
	await screen.findByRole('table', { name: 'People' });
}
beforeEach(() => {
	goto.mockClear();
	shared.users.clear();
});
afterEach(() => {
	cleanup();
	toast.list = [];
	live.stop();
	demo.stop();
	history.replaceState(null, '', '/app/');
});

const other = () => demo.world.db.users.find((u) => u.ssoLinked && !u.managed && !u.disabled && u.id !== 'usr_priya')!;
async function fromMenu(name: string, item: string | RegExp) {
	(await screen.findByRole('button', { name: `More for ${name}` })).dispatchEvent(
		new PointerEvent('pointerdown', { bubbles: true, button: 0 })
	);
	(await screen.findByRole('menuitem', { name: item })).click();
}
/** Waits until it asks to sign in again, and returns the place it wants to come back to. */
async function asked() {
	await waitFor(() => expect(session.signInFor).toHaveBeenCalledOnce());
	return vi.mocked(session.signInFor).mock.calls[0]![0] ?? '';
}

describe('with an old sign-in', () => {
	it('asks before it shows an empty form, and comes back to it', async () => {
		await open(9);
		(await screen.findByRole('button', { name: 'Add a person' })).click();
		expect(await asked()).toBe('#add');
		expect(screen.queryByRole('dialog')).toBeNull();
	});

	it.each([
		['Set a new password', 'password'],
		['Disable', 'disable'],
		['Remove passkeys', 'passkeys'],
		[/^Remove the .* link$/, 'unlink']
	])('asks before “%s”', async (item, place) => {
		await open(11);
		await fromMenu(other().name, item);
		expect(await asked()).toBe(`#${place}-${other().id}`);
		expect(screen.queryByRole('dialog')).toBeNull();
		expect(screen.queryByRole('alertdialog')).toBeNull();
	});

	it('asks before it lets somebody back in', async () => {
		await open(11);
		const { id, name } = other();
		demo.world.patch(demo.world.db.users, id, { disabled: true });
		await shared.users.refresh();
		await fromMenu(name, 'Enable');
		// Without a question of its own there's nothing to come back to.
		expect(await asked()).toBe('');
		expect(demo.world.db.users.find((u) => u.id === id)!.disabled).toBe(true);
	});

	it('leaves the rest of an account to edit', async () => {
		await open(11);
		const { id, name } = other();
		await fromMenu(name, 'Edit');
		const dialog = within(await screen.findByRole('dialog'));
		expect(dialog.queryByLabelText('Email address')).toBeNull();
		await fireEvent.input(dialog.getByLabelText('Name'), { target: { value: 'Someone Else' } });
		dialog.getByRole('button', { name: 'Save person' }).click();
		await waitFor(() => expect(demo.world.db.users.find((u) => u.id === id)!.name).toBe('Someone Else'));
		expect(session.signInFor).not.toHaveBeenCalled();

		await fromMenu('Someone Else', 'Edit');
		(await screen.findByRole('button', { name: 'Sign in again to change these' })).click();
		expect(await asked()).toBe(`#edit-${id}`);
	});

	it('keeps what was filled in when it got too old meanwhile', async () => {
		await open(5);
		(await screen.findByRole('button', { name: 'Add a person' })).click();
		const dialog = within(await screen.findByRole('dialog'));
		await fireEvent.input(dialog.getByLabelText('Name'), { target: { value: 'New Person' } });
		await fireEvent.input(dialog.getByLabelText('Email address'), { target: { value: 'new@example.com' } });
		demo.world.signedInAt = Date.now() - 11 * MIN;
		dialog.getByRole('button', { name: 'Add person' }).click();
		const link = await dialog.findByRole('link', { name: 'Sign in again in a new tab' });
		expect(link.getAttribute('target')).toBe('_blank');
		expect(new URL(link.getAttribute('href')!, location.origin).searchParams.get('next')).toBe('/app/settings/people');

		demo.world.signedInAt = Date.now();
		dialog.getByRole('button', { name: 'Add person' }).click();
		await waitFor(() => expect(demo.world.db.users.some((u) => u.email === 'new@example.com')).toBe(true));
	});
});

describe('after signing in again', () => {
	it('opens the form that was asked for, once', async () => {
		await open(0, '#add');
		await screen.findByRole('dialog', { name: 'Add a person' });
		// A reload must not open it again.
		expect(goto).toHaveBeenCalledWith('/app/settings/people', { replace: true, shallow: true });
	});

	it('does nothing by itself, because anybody can make such a link', async () => {
		await open(0);
		const { id, name } = other();
		cleanup();
		demo.stop();
		await open(0, `#disable-${id}`);
		const question = within(await screen.findByRole('alertdialog', { name: `Disable the account of ${name}?` }));
		expect(demo.world.db.users.find((u) => u.id === id)!.disabled).toBe(false);
		question.getByRole('button', { name: 'Disable account' }).click();
		await waitFor(() => expect(demo.world.db.users.find((u) => u.id === id)!.disabled).toBe(true));
	});

	it.each(['#disable-usr_nobody', '#__proto__-usr_priya', '#', '#add-', '#disable'])('ignores %s', async (hash) => {
		await open(0, hash);
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(screen.queryByRole('dialog')).toBeNull();
		expect(screen.queryByRole('alertdialog')).toBeNull();
	});

	it('shows no form to people who may not use it', async () => {
		const { db } = (await signInToDemo()).world;
		await open(0, '#add', db.users.find((u) => u.role === 'responder' && !u.disabled)!.id);
		await new Promise((resolve) => setTimeout(resolve, 50));
		expect(screen.queryByRole('dialog')).toBeNull();
	});
});

it('sends admins to their profile for their own password', async () => {
	await open(0);
	const own = demo.world.db.users.find((u) => u.id === 'usr_priya')!;
	(await screen.findByRole('button', { name: `More for ${own.name}` })).dispatchEvent(
		new PointerEvent('pointerdown', { bubbles: true, button: 0 })
	);
	const item = await screen.findByRole('menuitem', { name: 'Change your password' });
	expect(item.getAttribute('href')).toBe('/app/me#password');
	expect(screen.queryByRole('menuitem', { name: 'Set a new password' })).toBeNull();
});

describe('in the profile', () => {
	const profile = async (minutes: number, hasPassword: boolean, hash = '') => {
		await open(minutes);
		cleanup();
		Object.assign(session.user, { hasPassword, ssoLinked: false, managed: false });
		history.replaceState(null, '', '/app/me');
		page.url = new URL(`http://localhost/app/me${hash}`);
		render(SignIn, { user: { ...session.user }, onchanged: () => Promise.resolve() });
	};

	it('asks before a first password, and not before a new one', async () => {
		await profile(11, false);
		screen.getByRole('button', { name: 'Set a password' }).click();
		expect(await asked()).toBe('#password');
		cleanup();
		demo.stop();
		await profile(11, true);
		screen.getByRole('button', { name: 'Change password' }).click();
		await screen.findByLabelText('Current password');
		expect(session.signInFor).not.toHaveBeenCalled();
	});

	it('opens the form for whoever comes back for it', async () => {
		await profile(0, false, '#password');
		screen.getByLabelText('New password');
	});

	it.each([11, 0])('asks before linking, %d minutes after signing in', async (minutes) => {
		await profile(minutes, true);
		const link = await screen.findByRole('link', { name: 'Link my account' });
		const click = new MouseEvent('click', { bubbles: true, cancelable: true });
		// Going there is the browser's part, which this one doesn't have.
		link.addEventListener('click', (event) => setTimeout(() => event.preventDefault()));
		link.dispatchEvent(click);
		if (minutes) expect(await asked()).toBe('');
		else expect(session.signInFor).not.toHaveBeenCalled();
		expect(click.defaultPrevented).toBe(minutes > 0);
	});
});

describe('passkeys', () => {
	const theirs = () => demo.world.db.passkeys.filter((k) => k.userId === other().id);

	it('are counted, and removed after a question', async () => {
		await open(0);
		const { name } = other();
		expect(screen.getByRole('table', { name: 'People' }).textContent).toContain('Harbour Lane and 1 passkey');
		await fromMenu(name, 'Remove passkeys');
		const question = within(await screen.findByRole('alertdialog', { name: `Remove the passkey of ${name}?` }));
		question.getByText(/^They're signed out everywhere/);
		question.getByText('They can still sign in with Harbour Lane.');
		expect(theirs()).toHaveLength(1);
		question.getByRole('button', { name: 'Remove passkeys' }).click();
		await waitFor(() => expect(theirs()).toHaveLength(0));
	});

	it.each([false, true])('stay with a new password unless somebody says otherwise: %s', async (remove) => {
		await open(0);
		const { id, name } = other();
		await fromMenu(name, 'Set a new password');
		const dialog = within(await screen.findByRole('dialog'));
		dialog.getByText('They also have 1 passkey, which keeps working.');
		await fireEvent.input(dialog.getByLabelText('New password'), { target: { value: 'correct horse battery' } });
		if (remove) await fireEvent.click(dialog.getByLabelText('Remove it too'));
		dialog.getByRole('button', { name: 'Set password' }).click();
		await waitFor(() => expect(demo.world.db.users.find((u) => u.id === id)!.hasPassword).toBe(true));
		expect(theirs()).toHaveLength(remove ? 0 : 1);
	});

	it('of your own are in your profile', async () => {
		await open(0);
		(await screen.findByRole('button', { name: 'More for Priya Raman' })).dispatchEvent(
			new PointerEvent('pointerdown', { bubbles: true, button: 0 })
		);
		const item = await screen.findByRole('menuitem', { name: 'Your passkeys' });
		expect(item.getAttribute('href')).toBe('/app/me#passkeys');
	});

	it('say what is left when single sign-on is unlinked', async () => {
		await open(0);
		await fromMenu(other().name, /^Remove the .* link$/);
		within(await screen.findByRole('alertdialog')).getByText('They can still sign in with a passkey.');
	});
});
