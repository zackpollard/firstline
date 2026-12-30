import { cleanup, render, screen } from '@testing-library/svelte';
import { afterEach, expect, it } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import PeoplePage from './+page.svelte';

afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
});

it('tells admins who confirms with a passkey, and whose way in the provider does not decide', async () => {
	const demo = await signInToDemo();
	render(PeoplePage);
	await screen.findByText('Harbour Lane and 1 passkey, asked before approving');
	screen.getByText('Password, Harbour Lane and 2 passkeys');
	screen.getByText(/^Can also sign in without Harbour Lane: Priya Raman and Jonah Reyes\. If they leave/);
	expect(screen.queryByText(/^Admins who can't sign in/)).toBeNull();
	cleanup();
	clearShared();
	demo.world.patch(demo.world.db.users, 'usr_priya', { hasPassword: false });
	demo.world.db.passkeys = [];
	render(PeoplePage);
	await screen.findByText(/^Admins who can't sign in while Harbour Lane is down: Priya Raman\. A passkey/);
	expect(screen.queryByText(/^Can also sign in/)).toBeNull();
	demo.stop();
});

it('tells nobody else', async () => {
	const demo = await signInToDemo('usr_tom');
	render(PeoplePage);
	await screen.findByRole('table', { name: 'People' });
	expect(screen.queryByText(/asked before approving|Can also sign in|passkey/)).toBeNull();
	demo.stop();
});
