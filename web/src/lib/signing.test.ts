import { cleanup, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, call, newSession } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { session } from '#lib/session.svelte.ts';
import { fakePasskeys, signInToDemo } from '../test-helpers.ts';
import { needs } from './needs/needs.svelte.ts';
import SigningTestPage from './SigningTestPage.svelte';

let demo: Awaited<ReturnType<typeof signInToDemo>>;
let device: ReturnType<typeof fakePasskeys>;
const cancelled = new DOMException('The operation either timed out or was not allowed.', 'NotAllowedError');

beforeEach(async () => {
	demo = await signInToDemo();
	demo.world.patch(demo.world.db.users, 'usr_priya', { signsApprovals: true });
	await session.load(fetch);
	device = fakePasskeys();
	device.has(demo, 'usr_priya');
	render(SigningTestPage);
});
afterEach(() => {
	needs.open = false;
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	device.stop();
	localStorage.clear();
});

describe('approving', () => {
	const waiting = () => demo.world.db.toolCalls.find((c) => c.tool === 'storage__set_quota')!;
	async function asked() {
		needs.open = true;
		return within(await screen.findByRole('article', { name: 'Approve storage__set_quota' }));
	}

	it('asks for the passkey at once, because the page shows what it is for', async () => {
		const approval = await asked();
		approval.getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(waiting().status).not.toBe('pending_approval'));
		expect(waiting().decidedBy).toBe('usr_priya');
		expect(device.signed).toHaveLength(1);
		expect(screen.queryByRole('alertdialog')).toBeNull();
		expect(demo.world.db.timeline.at(-1)?.title).toMatch(/ with their passkey "/);
	});

	it('leaves what goes with the yes as it is while it is being signed', async () => {
		const approval = await asked();
		const again = approval.getByRole<HTMLInputElement>('checkbox', { name: /Don't ask again/ });
		again.click();
		let sign = () => {};
		vi.spyOn(navigator.credentials, 'get').mockImplementationOnce(
			() => new Promise((_, reject) => (sign = () => reject(cancelled)))
		);
		approval.getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(navigator.credentials.get).toHaveBeenCalled());
		expect(again.disabled).toBe(true);
		expect(again.checked).toBe(true);
		sign();
		await approval.findByText('Nothing was approved. Try again, or reject it.');
		expect(again.disabled).toBe(false);
	});

	it('approves nothing when they leave it, and says what may be wrong', async () => {
		device.says = cancelled;
		const approval = await asked();
		approval.getByRole('button', { name: 'Approve' }).click();
		await approval.findByText('Nothing was approved. Try again, or reject it.');
		approval.getByText('No passkey on this device?');
		expect(waiting().status).toBe('pending_approval');
		device.says = undefined;
		approval.getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(waiting().status).not.toBe('pending_approval'));
	});

	it('shows what changed, and signs it only after another press', async () => {
		const approval = await asked();
		demo.world.patch(demo.world.db.toolCalls, waiting().id, { args: { ...(waiting().args as object), quota: '900G' } });
		approval.getByRole('button', { name: 'Approve' }).click();
		await approval.findByText('This changed while you were looking. Read it again.');
		approval.getByText(/900G/);
		expect(device.signed).toHaveLength(0);
		expect(waiting().status).toBe('pending_approval');
		approval.getByRole('button', { name: 'Approve' }).click();
		await waitFor(() => expect(waiting().status).not.toBe('pending_approval'));
		expect(device.signed).toHaveLength(1);
	});

	it('leads to the address where the passkey works', async () => {
		const { me } = session;
		vi.spyOn(session, 'me', 'get').mockReturnValue({ ...me, passkeyAddress: 'https://firstline.example.com' });
		const approval = await asked();
		expect(approval.getByRole('link', { name: 'Approve' }).getAttribute('href')).toMatch(
			/^https:\/\/firstline\.example\.com\/app\/incidents\/.+#needs$/
		);
		expect(approval.queryByRole('button', { name: 'Approve similar' })).toBeNull();
		approval.getByRole('button', { name: 'Reject' });
		vi.restoreAllMocks();
	});
});

describe('a change of who may act', () => {
	const change = () => call(api.PATCH('/api/v1/users/{id}', { params: { path: { id: 'usr_mette' } }, body: { role: 'admin' } }));
	const role = () => demo.world.db.users.find((u) => u.id === 'usr_mette')?.role;
	const dialog = async () => within(await screen.findByRole('alertdialog'));

	it('shows what it is for while the browser asks, and leaves it when they do', async () => {
		device.waits = true;
		const changing = change();
		const refused = expect(changing).rejects.toMatchObject({
			message: "Nothing was changed, because you didn't confirm it with your passkey."
		});
		const asked = await dialog();
		asked.getByText(/Mette Lund \(usr_mette\)/);
		asked.getByText(/PATCH \/api\/v1\/users\/usr_mette/);
		asked.getByRole('button', { name: 'Cancel' }).click();
		await refused;
		expect(role()).toBe('viewer');
	});

	it('can be tried again without sending the form again', async () => {
		device.says = cancelled;
		const changing = change();
		const asked = await dialog();
		await asked.findByText("That didn't work. Try again.");
		device.says = undefined;
		asked.getByRole('button', { name: 'Use your passkey' }).click();
		await changing;
		expect(role()).toBe('admin');
		await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull());
	});

	it('asks one after the other', async () => {
		await Promise.all([
			change(),
			call(api.PATCH('/api/v1/users/{id}', { params: { path: { id: 'usr_tom' } }, body: { name: 'Tom O.' } }))
		]);
		expect(device.signed).toHaveLength(2);
		expect(role()).toBe('admin');
	});

	it('is dropped when somebody else signs in here meanwhile', async () => {
		const get = navigator.credentials.get.bind(navigator.credentials);
		vi.spyOn(navigator.credentials, 'get').mockImplementationOnce((options) => {
			newSession();
			return get(options);
		});
		await expect(change()).rejects.toMatchObject({ status: 401 });
		expect(role()).toBe('viewer');
	});

	it('asks nobody who has the switch off', async () => {
		demo.world.patch(demo.world.db.users, 'usr_priya', { signsApprovals: false });
		await change();
		expect(device.signed).toHaveLength(0);
	});

	it('says so when a proxy drops the header', async () => {
		const send = fetch;
		vi.stubGlobal('fetch', (request: Request) => {
			request.headers.delete('Firstline-Passkey');
			return send(request);
		});
		await expect(change()).rejects.toMatchObject({
			message: expect.stringContaining('removes the Firstline-Passkey header')
		});
		expect(role()).toBe('viewer');
	});
});
