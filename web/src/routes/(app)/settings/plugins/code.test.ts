import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { fileAt } from '../../../../demo/plugin-files.ts';
import { api, call, ifMatch, versioned } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import Lines from '#lib/plugins/Lines.svelte';
import Lock from '#lib/plugins/Lock.svelte';
import Uses from '#lib/plugins/Uses.svelte';
import Named from '#lib/requests/Named.svelte';
import StoreForm from '#lib/requests/StoreForm.svelte';
import type { Looked } from '#lib/plugins/plugins.ts';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { signInToDemo } from '../../../../test-helpers.ts';
import Plugins from './+page.svelte';
import PluginPage from './[id]/+page@(app).svelte';
import Add from './add/+page@(app).svelte';

const { page, goto } = vi.hoisted(() => ({
	page: { params: {} as Record<string, string>, url: new URL('http://localhost/app/settings/plugins') },
	goto: vi.fn(() => Promise.resolve())
}));
vi.mock('$app/state', () => ({ page }));
vi.mock('$app/navigation', async (original) => ({ ...(await original<object>()), goto }));

let demo: Awaited<ReturnType<typeof signInToDemo>>;
const button = (name: string | RegExp) => screen.findByRole('button', { name });
const said = () => document.body.textContent.replaceAll(/\s+/g, ' ');
function open(id: string) {
	page.params = { id };
	render(ConfirmHost);
	render(PluginPage);
}
async function lookAt(address: string) {
	render(Add);
	await fireEvent.input(await screen.findByLabelText(/Or its address/), { target: { value: address } });
	await fireEvent.click(await button('Look at it'));
}

beforeEach(async () => {
	window.scrollTo = () => {};
	demo = await signInToDemo();
});
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	vi.clearAllMocks();
});

it('says what the code adds, who uses that, and what went wrong', async () => {
	open('lockers');
	await screen.findByRole('heading', { name: 'House lockers 1.2.0' });
	expect(await screen.findByRole('link', { name: 'front-door' })).toBeTruthy();
	await screen.findByText(/Cannot read property 'number' of undefined/);
	await screen.findByText('the service says that it runs 4.2');
	// It has nothing to pick, so nothing offers that.
	expect(screen.queryByText('What came from it')).toBeNull();
	expect(screen.queryByText('What you want from it')).toBeNull();
});

it('has nothing to read as long as the code is fine, and says how to use it', async () => {
	demo.world.db.plugins.find((p) => p.file.includes('House lockers'))!.runs = [];
	demo.world.db.catalog.secretStores = demo.world.db.catalog.secretStores.filter((s) => s.name !== 'front-door');
	open('lockers');
	await screen.findByText('Nothing to read');
	expect(said()).toContain('Nothing uses it yet. Connect a store of this kind.');
});

it('removing it says what stops working', async () => {
	open('lockers');
	await screen.findByRole('heading', { name: 'House lockers 1.2.0' });
	(await button('More for House lockers')).dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: 'Remove' }));
	const dialog = await screen.findByRole('dialog');
	expect(dialog.textContent!.replaceAll(/\s+/g, ' ')).toContain('The secret store front-door stops working.');
});

it('an update of the code can be installed with nothing to pick', async () => {
	await lookAt('https://lockers.example/lockers-1.3.0.json');
	await fireEvent.click(await button('Update to 1.3.0'));
	await waitFor(() => expect(goto).toHaveBeenCalledWith(expect.stringContaining('settings/plugins/lockers')));
	expect(demo.world.db.plugins.find((p) => p.file.includes('House lockers'))!.file).toBe(fileAt('lockers'));
});

it('a server without the lock says so, and only an admin who read why lets it run there', async () => {
	demo.world.db.pluginLock.without = 1;
	await lookAt('https://lockers.example/lockers-1.3.0.json');
	await screen.findByText("Its code can't run here", { selector: 'p, h2, h3, strong, div' });
	expect(
		(await button(/Update to 1.3.0/)).getAttribute('aria-disabled') ?? (await button(/Update to 1.3.0/)).hasAttribute('disabled')
	).toBeTruthy();
	cleanup();

	render(ConfirmHost);
	render(Plugins);
	await screen.findByText("The code of plugins doesn't run on this server");
	await fireEvent.click(await button('Run it without the lock'));
	const dialog = await screen.findByRole('alertdialog').catch(() => screen.findByRole('dialog'));
	expect(dialog.textContent).toContain('its key and every login in it');
	expect(demo.world.db.pluginLock.allowed).toBe(false);
	await fireEvent.click(within(dialog).getByRole('button', { name: 'Run it without the lock' }));
	await screen.findByText("Plugins' code runs without the lock");
	expect(demo.world.db.pluginLock.allowed).toBe(true);
	await fireEvent.click(await button('Only run it with the lock'));
	await waitFor(() => expect(demo.world.db.pluginLock.allowed).toBe(false));
});

it('only an admin hears about the lock', async () => {
	demo.stop();
	demo = await signInToDemo('usr_tom');
	demo.world.db.pluginLock.without = 1;
	render(Plugins);
	await screen.findByText('House lockers');
	expect(said()).not.toContain("doesn't run on this server");
});

it('says before the install what an earlier one left behind', () => {
	const use = { family: 'secretStore', kind: 'lockers.lockers', name: 'front-door', gone: false, again: false };
	const look: Looked = {
		...{ id: 'lockers', name: 'House lockers', version: '1.2.0', by: '', home: '', origin: '', sha256: 'b', agreement: 'c' },
		...{ installed: '', installedProblem: '', installedSha256: '', managed: false, lines: [], fields: [], left: [], doubts: [] },
		...{
			items: [],
			provides: [],
			cannotRun: '',
			uses: [use],
			earlier: { version: '1.2.0', at: '2026-12-01T10:00:00Z', same: true }
		}
	};
	render(Uses, { look });
	expect(said()).toContain("You've had this very file before");
	expect(said()).toContain("The secret store front-door is still set up and works again once it's installed.");
	cleanup();
	render(Uses, { look: { ...look, uses: [{ ...use, again: true }] } });
	expect(said()).toContain('was for another file, so this one');
	expect(said()).not.toContain('this very file');
	cleanup();
	render(Uses, { look: { ...look, installed: '1.1.0', uses: [{ ...use, gone: true }] } });
	expect(said()).toContain("It doesn't add what the secret store front-door needs.");
	cleanup();
	// Another file with that ID gets a store that has no login. Nobody knows yet whether it works.
	render(Uses, { look: { ...look, earlier: { ...look.earlier!, same: false } } });
	expect(said()).toContain('The secret store front-door is still set up, and would go on with this file.');
	expect(said()).not.toContain('works again');
	cleanup();
	// A login that's saved is used by what takes the place of the plugin, whether anything can be ticked or not.
	render(Uses, { look: { ...look, installed: '1.3.0', earlier: undefined, doubts: ['This is an older version.'] } });
	expect(said()).toContain('The secret store front-door goes on with this file, with the login it has.');
});

it('has room for two kinds that say the same', () => {
	const line = { about: 'Your login', text: 'It can use that for whatever the login allows.', new: true };
	render(Lines, { lines: [line, { ...line, about: 'It adds' }, line] });
	expect(screen.getAllByText('Your login')).toHaveLength(2);
});

it("says so when it can't find out about the lock", async () => {
	const away = vi
		.spyOn(globalThis, 'fetch')
		.mockImplementation(() => Promise.resolve(Response.json({ detail: 'The database is away.' }, { status: 503 })));
	render(Lock);
	await screen.findByText(/couldn't find out whether the code of plugins runs here/);
	await screen.findByText(/The database is away/);
	await button('Try again');
	away.mockRestore();
});

it('invites nobody to use a plugin that is off', async () => {
	const plugin = demo.world.db.plugins.find((p) => p.file.includes('House lockers'))!;
	plugin.enabled = false;
	demo.world.db.catalog.secretStores = demo.world.db.catalog.secretStores.filter((s) => s.name !== 'front-door');
	open('lockers');
	await screen.findByText(/Nothing uses it yet/);
	expect(screen.queryByRole('link', { name: 'Connect a store of this kind' })).toBeNull();
});

it('keeps a login out of the list of stores in the demo too', async () => {
	const { catalog } = demo.world.db;
	const store = catalog.secretStores.find((s) => s.name === 'front-door')!;
	const { list, version } = await versioned(api.GET('/api/v1/requests'));
	await call(
		api.PUT('/api/v1/requests', {
			params: { header: ifMatch(version) },
			body: { ...list, secretStores: [{ ...store, config: { ...store.config, token: 'only-for-the-demo' } }] }
		})
	);
	expect(JSON.stringify(demo.world.db.catalog)).not.toContain('only-for-the-demo');
});

it('shows no form of a store for another plugin than the one that is there', async () => {
	render(Named, { secrets: true });
	await screen.findByText(/Plugin by Marlow Controls/);
	const row = screen.getByText('front-door').closest('.row') as HTMLElement;
	await fireEvent.click(within(row).getByRole('button', { name: 'Edit' }));
	await screen.findByLabelText('Address');
	expect(said()).not.toContain('Its plugin changed just now');
	cleanup();
	// The catalog is there already, and what the kinds ask for is still that of the plugin before.
	demo.world.db.plugins.find((p) => p.file.includes('House lockers'))!.at = '2026-12-30T11:00:00Z';
	const store = demo.world.db.catalog.secretStores.find((s) => s.name === 'front-door')!;
	const { list } = await versioned(api.GET('/api/v1/requests'));
	render(StoreForm, { row: store, installed: list.installed, save: () => Promise.resolve() });
	await screen.findByText('Its plugin changed just now');
	expect((await button(/^Save store/)).getAttribute('aria-disabled')).toBe('true');
});

it('keeps what it knew about the lock, and says that it may be old', async () => {
	demo.world.db.pluginLock.without = 1;
	render(Lock);
	await screen.findByText(/doesn't run on this server/);
	const away = vi
		.spyOn(globalThis, 'fetch')
		.mockImplementation(() => Promise.resolve(Response.json({ detail: 'The database is away.' }, { status: 503 })));
	demo.world.publish('settings.changed', null, '');
	await screen.findByText(/couldn't find out whether the code of plugins runs here/);
	expect(said()).not.toContain("doesn't run on this server");
	away.mockRestore();
});

it('tells the crash of another file from one of this file', async () => {
	const plugin = demo.world.db.plugins.find((p) => p.file.includes('House lockers'))!;
	plugin.runs = plugin.runs!.map((run) => ({ ...run, other: true }));
	open('lockers');
	await screen.findAllByText(/in another file of 1\.2\.0/);
});
