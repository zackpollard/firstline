import { cleanup, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { signInToDemo } from '../../../../test-helpers.ts';
import Secrets from './+page.svelte';

let demo: Awaited<ReturnType<typeof signInToDemo>>;
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	document.body.innerHTML = '';
});

const row = async (name: string) => (await screen.findAllByText(name)).map((it) => it.closest('li')).find(Boolean)!;
async function remove(name: string) {
	const buttons = (await row(name)).querySelectorAll('button');
	[...buttons].find((b) => b.textContent!.trim() === 'Delete')!.click();
	return (await screen.findByRole('alertdialog').catch(() => screen.getByRole('dialog'))).textContent!;
}

it("doesn't call a secret unused before it knows", async () => {
	demo = await signInToDemo();
	const answers = globalThis.fetch;
	vi.stubGlobal('fetch', (request: Request) =>
		new URL(request.url).pathname === '/api/v1/requests' ? new Promise(() => {}) : answers(request)
	);
	render(ConfirmHost);
	render(Secrets);
	const said = await remove('storage_token');
	expect(said).toContain("Firstline couldn't check everything that may use it.");
	expect(said).not.toContain('Nothing in these settings uses it');
});

it('says when something needs a secret that is gone, and leaves out those kept elsewhere', async () => {
	demo = await signInToDemo();
	demo.world.db.secrets = ['anthropic_api_key', 's3_status', 'spare'];
	demo.world.db.catalog.secrets.push({ name: 'outside', store: 'keys', key: 'OUTSIDE' });
	demo.world.db.catalog.requests[0]!.headers = {};
	demo.world.db.catalog.requests[0]!.body = String.raw`{"key":"{{secret.\u0073torage_token}}"}`;
	demo.world.db.catalog.requests[1]!.headers = { Authorization: 'Bearer {{secret.outside}}' };
	render(ConfirmHost);
	render(Secrets);
	await screen.findByText('Not used by any of these settings');
	expect(await remove('spare')).toContain('Nothing in these settings uses it');
	await screen.findByText("storage_token isn't stored");
	expect(document.body.textContent).toMatch(/Request queue-length, and that fails without it/);
	await waitFor(() => expect(screen.queryByText("outside isn't stored")).toBeNull());
});
