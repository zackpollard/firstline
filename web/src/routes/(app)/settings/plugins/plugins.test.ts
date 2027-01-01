import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fileAt } from '../../../../demo/plugin-files.ts';
import type { DemoPlugin } from '../../../../demo/plugins.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import type { Looked } from '#lib/plugins/plugins.ts';
import Review from '#lib/plugins/Review.svelte';
import ConfirmHost from '#lib/ui/ConfirmHost.svelte';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import Runbook from '../../runbooks/[id]/+page.svelte';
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
const box = (name: string | RegExp) => screen.findByRole<HTMLInputElement>('checkbox', { name });
const type = (input: HTMLElement, value: string) => fireEvent.input(input, { target: { value } });
const said = () => document.body.textContent.replaceAll(/\s+/g, ' ');
const request = (name: string) => demo.world.db.catalog.requests.find((r) => r.name === name);
const heating = () => demo.world.db.plugins.find((p: DemoPlugin) => p.file.includes('"id": "heating"'));

async function lookAt(address: string) {
	render(Add);
	await type(await screen.findByLabelText(/Or its address/), address);
	await fireEvent.click(await button('Look at it'));
}
function open(id: string) {
	page.params = { id };
	render(ConfirmHost);
	render(PluginPage);
}
/** Looks at the demo's newer file for the heating, after somebody edited it. */
async function lookAtEdited(change: (text: string) => string) {
	render(ConfirmHost);
	render(Add);
	const file = new File([change(fileAt('heating'))], 'heating.json');
	await fireEvent.change(await screen.findByLabelText(/^File/), { target: { files: [file] } });
	await fireEvent.click(await button('Look at it'));
}
async function fromMenu(item: string) {
	(await button('More for Heating')).dispatchEvent(new PointerEvent('pointerdown', { bubbles: true, button: 0 }));
	await fireEvent.click(await screen.findByRole('menuitem', { name: item }));
}

beforeEach(async () => {
	window.scrollTo = () => {};
	demo = await signInToDemo();
});
afterEach(() => {
	cleanup();
	goto.mockClear();
	toast.list = [];
	live.stop();
	clearShared();
	demo.stop();
	document.body.innerHTML = '';
});

describe('adding a plugin', () => {
	it('shows what somebody agrees to first, stores nothing yet, and then installs what was ticked', async () => {
		await lookAt('https://tools.example/library-2.0.0.json');
		await screen.findByRole('heading', { name: 'Install Photo library 2.0.0?' });
		expect(said()).toContain('The address you enter, and nothing else.');
		expect(demo.world.db.plugins.some((p) => p.file.includes('Photo library'))).toBe(false);
		expect((await box('library-queues')).checked).toBe(true);
		expect((await box('Checks named *search*')).checked).toBe(false);

		await fireEvent.click(await box('Photo library')); // the tool server
		await type(screen.getByLabelText('Address'), 'https://photos.example');
		await fireEvent.click(await button('Install it'));
		await waitFor(() => expect(screen.getAllByText(/is required/).length).toBeGreaterThan(0));
		expect(demo.world.db.plugins.some((p) => p.file.includes('Photo library'))).toBe(false);
		expect(said()).toContain('The requests send it to photos.example, and nowhere else.');

		await type(await screen.findByLabelText('New API key'), 'a-long-enough-key');
		await fireEvent.click(await button('Install it'));
		await waitFor(() => expect(goto).toHaveBeenCalledWith(expect.stringMatching(/settings\/plugins\/library$/)));
		expect(request('library-queues')!.url).toBe('https://photos.example/api/queues');
		expect(request('library-queues')!.ask).toBe('always');
		expect(demo.world.db.runbooks.find((r) => r.slug === 'library-disk-full')!.draft).toBe(true);
		expect(demo.world.db.mcpServers.some((s) => s.slug === 'library')).toBe(false);
	});

	it("only asks for what the ticked things need, and doesn't lose what was typed", async () => {
		await lookAt('https://tools.example/library-2.0.0.json');
		await type(await screen.findByLabelText('Address'), 'https://photos.example');
		const names = ['library-queues', 'library-resume', 'Photo library'];
		for (const name of names) await fireEvent.click(await box(name));
		expect(screen.queryByLabelText('Address')).toBeNull();
		await fireEvent.click(await box('library-queues'));
		expect((await screen.findByLabelText<HTMLInputElement>('Address')).value).toBe('https://photos.example');
	});

	it("says what's wrong with a file, without a word from it being a link or a tag", async () => {
		render(Add);
		const bad = new File(['{"format": 1}'], 'acme-1.0.0.json');
		await fireEvent.change(await screen.findByLabelText(/^File/), { target: { files: [bad] } });
		await fireEvent.click(await button('Look at it'));
		await screen.findByText("What's wrong with the file");
		expect(said()).toContain("isn't a plugin");
	});

	it("says that a file is empty, and not that it isn't a plugin", async () => {
		render(Add);
		await fireEvent.change(await screen.findByLabelText(/^File/), { target: { files: [new File([], 'acme.json')] } });
		await fireEvent.click(await button('Look at it'));
		await screen.findByText(/This file is empty/);
	});

	it('offers the stored secrets that a request may send, and names the others', async () => {
		demo.world.db.secrets.push('photos_key');
		const { catalog } = demo.world.db;
		const vault = { name: 'from_vault', hosts: ['photos.example'], store: 'keys', key: 'x' };
		demo.world.db.catalog = { ...catalog, secrets: [...catalog.secrets, vault, { name: 'scripts_only', runners: ['atlas'] }] };
		await lookAt('https://tools.example/library-2.0.0.json');
		const select = await screen.findByLabelText('API key');
		await fireEvent.click(select);
		const options = (await screen.findAllByRole('option')).map((o) => o.textContent.trim());
		expect(options).toContain('from_vault, stored for photos.example');
		expect(options.join()).not.toMatch(/photos_key|scripts_only|anthropic_api_key/);
		expect(said()).toMatch(/photos_key, s3_status and smtp_password are stored too, but no request may send them yet/);
	});

	it('asks before what was typed and ticked is lost, and says where the page is after that', async () => {
		render(ConfirmHost);
		await lookAt('https://tools.example/library-2.0.0.json');
		await type(await screen.findByLabelText('Address'), 'https://photos.example');
		await fireEvent.click((await screen.findAllByRole('button', { name: 'Look at another file' }))[0]!);
		await fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }));
		await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull());
		expect(screen.getByLabelText<HTMLInputElement>('Address').value).toBe('https://photos.example');

		await fireEvent.click(await button('Look at another file'));
		await fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Look at another file' }));
		await screen.findByRole('heading', { name: 'Add a plugin' });
		await waitFor(() => expect(document.activeElement?.textContent).toBe('Add a plugin'));
	});

	it('puts what is wrong with a new key where it was typed', async () => {
		const { catalog } = demo.world.db;
		const vault = { name: 'from_vault', hosts: ['photos.example'], store: 'keys', key: 'x' };
		demo.world.db.catalog = { ...catalog, secrets: [...catalog.secrets, vault] };
		await lookAt('https://tools.example/library-2.0.0.json');
		await type(await screen.findByLabelText('Address'), 'https://photos.example');
		await type(await screen.findByLabelText('New API key'), 'short');
		await fireEvent.click(await button('Install it'));
		const wrong = await screen.findByText(/at least 8 characters/); // and it's there once
		const key = screen.getByLabelText('New API key');
		expect(key.getAttribute('aria-describedby')).toContain(wrong.id);
		await waitFor(() => expect(document.activeElement).toBe(key));

		// The one that's chosen instead can be wrong too.
		await fireEvent.change(screen.getByLabelText('API key'), { target: { value: 'from_vault' } });
		demo.world.db.catalog = catalog;
		await fireEvent.click(await button('Install it'));
		const gone = await screen.findByText(/isn't there any more/i);
		expect(screen.getByLabelText('API key').getAttribute('aria-describedby')).toContain(gone.id);
	});

	it('says how to find a mistake only to somebody whose file has one', async () => {
		const file = fileAt('heating').replace('"format": 1', '"format": 7');
		render(Add);
		await fireEvent.change(await screen.findByLabelText(/^File/), { target: { files: [new File([file], 'a.json')] } });
		await fireEvent.click(await button('Look at it'));
		await screen.findByText("What's wrong with the file");
		expect(said()).not.toContain('firstline plugin test');
	});

	it('takes a file or an address, one of them', async () => {
		render(Add);
		await fireEvent.click(await button('Look at it'));
		await screen.findByText('Choose a file or enter an address, one of them.');
	});
});

describe('updating one', () => {
	it('keeps what somebody changed, replaces what nobody did, and can go back', async () => {
		const mine = { ...request('heating-status')!, description: 'My own words.' };
		const { catalog } = demo.world.db;
		demo.world.db.catalog = { ...catalog, requests: catalog.requests.map((r) => (r.name === mine.name ? mine : r)) };
		await lookAt('https://heating.example/heating-1.1.0.json');
		await screen.findByRole('heading', { name: 'Update Heating from 1.0.0 to 1.1.0?' });
		const status = screen.getByRole('group', { name: /heating-status/ });
		expect(within(status).getByRole<HTMLInputElement>('radio', { name: /Keep the one you have/ }).checked).toBe(true);
		const book = screen.getByRole('group', { name: /The heating stays cold/ });
		expect(within(book).getByRole<HTMLInputElement>('radio', { name: /Replace it/ }).checked).toBe(true);
		// The responder goes by what a request says about itself, so that's part of what changed.
		expect(status.closest('li')!.textContent).toMatch(
			/What you have now.*My own words\..*What it was in 1\.0\.0.*its pressure\.\s.*What it is in 1\.1\.0.*its last fault\./s
		);
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		expect(request('heating-status')!.description).toBe('My own words.');
		expect(request('heating-reset')).toBeTruthy();
		const body = () => demo.world.db.runbooks.find((r) => r.slug === 'heating-cold')!.body;
		expect(body()).toContain('needs a technician');

		cleanup();
		open('heating');
		await screen.findByRole('heading', { name: 'Heating 1.1.0' });
		await fromMenu('Go back to 1.0.0');
		await waitFor(() => expect(said()).toContain('This deletes what the update added: heating-reset.'));
		await fireEvent.click(await button('Go back to 1.0.0'));
		await screen.findByRole('heading', { name: 'Heating 1.0.0' });
		expect(request('heating-reset')).toBeUndefined();
		expect(body()).not.toContain('needs a technician');
		expect(request('heating-status')!.description).toBe('My own words.');
	});
});

describe('a request that a monitor sends', () => {
	const watch = (request: string) => {
		const report = demo.world.db.monitors.find((m) => m.kind === 'app')!;
		report.name = 'Boiler health';
		report.config = { ...report.config, request };
	};

	it('is named before going back, and stays when the plugin is removed', async () => {
		await lookAt('https://heating.example/heating-1.1.0.json');
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		watch('heating-status');
		cleanup();
		open('heating');
		await screen.findByRole('heading', { name: 'Heating 1.1.0' });
		await fromMenu('Go back to 1.0.0');
		await waitFor(() =>
			expect(said()).toContain('After that, the monitor Boiler health sends heating-status as it was before, without asking.')
		);
		await fireEvent.click(await button('Go back to 1.0.0'));
		await screen.findByRole('heading', { name: 'Heating 1.0.0' });
		await fromMenu('Remove');
		await waitFor(() => expect(said()).toContain('heating-status stays, because the monitor Boiler health sends it.'));
		await fireEvent.click(await button('Remove plugin'));
		await waitFor(() => expect(heating()).toBeUndefined());
		expect(request('heating-status')).toBeTruthy();
		await waitFor(() => expect(goto).toHaveBeenLastCalledWith('/app/settings/plugins'));
	});

	it("isn't ticked in an update", async () => {
		watch('heating-status');
		const before = JSON.stringify(request('heating-status'));
		await lookAt('https://heating.example/heating-1.1.0.json');
		await screen.findByRole('heading', { name: 'Update Heating from 1.0.0 to 1.1.0?' });
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(heating()!.file).toContain('"version": "1.1.0"'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		expect(JSON.stringify(request('heating-status'))).toBe(before);
	});
});

describe('when somebody else was faster', () => {
	it('looks at the file again and says so, and saves nothing', async () => {
		await lookAt('https://heating.example/heating-1.1.0.json');
		await screen.findByRole('heading', { name: 'Update Heating from 1.0.0 to 1.1.0?' });
		const theirs = fileAt('heating').replace('"version": "1.1.0"', '"version": "1.0.5"');
		demo.world.db.plugins = demo.world.db.plugins.map((p) => ({ ...p, file: theirs }));
		await fireEvent.click(await button('Update to 1.1.0'));
		await screen.findByRole('heading', { name: 'Update Heating from 1.0.5 to 1.1.0?' });
		expect(toast.list.map((t) => t.text)).toEqual(['Somebody changed heating meanwhile. Look at it again.']);
		expect(goto).not.toHaveBeenCalled();
		expect(heating()!.file).toBe(theirs);
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
	});

	it('offers to install what they removed', async () => {
		await lookAt('https://heating.example/heating-1.1.0.json');
		await screen.findByRole('heading', { name: 'Update Heating from 1.0.0 to 1.1.0?' });
		demo.world.db.plugins = [];
		await fireEvent.click(await button('Update to 1.1.0'));
		await screen.findByRole('heading', { name: 'Install Heating 1.1.0?' });
		expect(toast.list.map((t) => t.text)).toEqual(['Somebody removed this plugin meanwhile. Look at the file again.']);
	});

	it("says on the plugin's page that it's gone, with a way back", async () => {
		open('heating');
		await screen.findByRole('heading', { name: 'Heating 1.0.0' });
		await fromMenu('Remove');
		const dialog = await screen.findByRole('dialog');
		demo.world.db.plugins = [];
		demo.world.publish('settings.changed');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Remove plugin' }));
		await within(dialog).findByText('Somebody else removed it already.');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }));
		await screen.findByText("This doesn't exist any more");
		await screen.findByRole('heading', { name: 'Plugin' });
		expect(screen.getByRole('link', { name: 'Plugins' })).toBeTruthy();
	});
});

describe('a file that may not be the next version', () => {
	it('says that the maker is another one, and leaves everything to the person', async () => {
		await lookAtEdited((text) => text.replace('Marlow Controls', 'Somebody Else').replace('"name": "Heating"', '"name": "Warm"'));
		await screen.findByRole('heading', { name: 'Replace heating 1.0.0 with this file?' });
		expect(said()).toContain(
			'You have Heating by Marlow Controls (https://heating.example/firstline), and this file calls itself'
		);
		expect(said()).toContain('1.0.0 of Heating, by Marlow Controls, from heating-1.0.0.json');
		expect((await box('heating-reset')).checked).toBe(false);
		for (const radio of screen.getAllByRole<HTMLInputElement>('radio', { name: /Keep the one you have/ }))
			expect(radio.checked).toBe(true);
		await fireEvent.click(await box('heating-reset'));
		await screen.findByLabelText('New API token'); // the stored one isn't chosen
		await button('Replace 1.0.0 with this file');
	});

	it('says that it is older, or another one with the same version', async () => {
		await lookAtEdited((text) => text.replace('1.1.0', '0.9.0'));
		await screen.findByText('This is an older version. You have 1.0.0, and this is 0.9.0.');
		await screen.findByRole('heading', { name: "What you haven't agreed to yet" });
		cleanup();
		await lookAtEdited((text) => text.replace('1.1.0', '1.0.0'));
		await screen.findByText(/another file with the same version/);
		await screen.findByText('What you agreed to before');
		expect(said()).toContain('Replace it with the one from this file');
	});
});

// It counts at once, so somebody has to see what for, and choose it.
it('an update shows what a check rule would do now, and leaves the choice to the person', async () => {
	const look: Looked = {
		...{ id: 'acme', name: 'Acme', version: '1.1.0', by: '', home: '', origin: '', sha256: 'b', agreement: 'c', managed: false },
		...{ installed: '1.0.0', installedProblem: '', installedSha256: 'a', lines: [], fields: [], left: [], doubts: [] },
		...{ provides: [], uses: [], cannotRun: '' },
		items: [
			{
				...{ kind: 'checkRule', name: 'names', title: 'Checks named *a*', preview: 'The component stays up when one fails' },
				...{ state: 'newer', itemId: 'rul_1', changed: false, draft: false, problem: '', now: '', added: false, fields: [] },
				...{ goes: '', before: 'Checks named Acme*', notes: ["You'd hear of a failure 60 minutes later."] },
				...{ replaced: false, monitors: [], checks: ['Database primary'], others: 2 }
			}
		]
	};
	render(Review, { look, file: () => Promise.resolve(''), ondone: () => {} });
	const rule = (await screen.findByRole('group', { name: /Checks named/ })).closest('li')!;
	expect(rule.textContent).toContain("In this version it's for Database primary. 2 more checks would fit");
	expect(rule.textContent).toContain('60 minutes later');
	expect(within(rule).getByRole<HTMLInputElement>('radio', { name: /Keep the one you have/ }).checked).toBe(true);
});

describe('the page of a plugin', () => {
	it('keeps what somebody is ticking while something else about it changes', async () => {
		await lookAt('https://tools.example/library-2.0.0.json');
		for (const name of ['library-queues', 'library-resume', 'The disk with the photos is full', 'Photo library'])
			await fireEvent.click(await box(name));
		await fireEvent.click(await button('Install it'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		cleanup();
		open('library');
		await fireEvent.click(await box('library-queues'));
		await type(await screen.findByLabelText('Address'), 'https://photos.example');
		await fireEvent.click(screen.getByRole('switch'));
		await screen.findByText("It's switched off");
		expect((await box('library-queues')).checked).toBe(true);
		expect(screen.getByLabelText<HTMLInputElement>('Address').value).toBe('https://photos.example');
	});

	it('copies the digest without the groups that it shows', async () => {
		const copied = vi.fn(() => Promise.resolve());
		Object.defineProperty(navigator, 'clipboard', { value: { writeText: copied }, configurable: true });
		open('heating');
		await fireEvent.click(await button('Copy the SHA-256'));
		expect(copied).toHaveBeenCalledWith(expect.stringMatching(/^[0-9a-f]{64}$/));
	});

	it('says that what somebody changed counts again, when an off one is removed', async () => {
		demo.world.db.runbooks.find((r) => r.slug === 'heating-cold')!.body += 'Mine.';
		open('heating');
		await fireEvent.click(await screen.findByRole('switch'));
		await screen.findByText("It's switched off");
		await fromMenu('Remove');
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent!.replaceAll(/\s+/g, ' ')).toContain('it counts again, although it was off');
	});

	it('adds more of it later', async () => {
		await lookAt('https://tools.example/library-2.0.0.json');
		for (const name of ['library-queues', 'library-resume', 'The disk with the photos is full', 'Photo library'])
			await fireEvent.click(await box(name));
		await fireEvent.click(await button('Install it'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		cleanup();

		open('library');
		await fireEvent.click(await button(/^Add/));
		await screen.findByText('Tick something first.');
		await fireEvent.click(await box('The disk with the photos is full'));
		await fireEvent.click(await button('Add it'));
		await screen.findByRole('link', { name: 'The disk with the photos is full' });
		await waitFor(() => expect(document.activeElement?.textContent).toBe('Photo library 2.0.0'));
		expect(screen.queryByRole('checkbox', { name: 'The disk with the photos is full' })).toBeNull();

		// A key that was typed once is a stored one from then on, and isn't stored a second time.
		await fireEvent.click(await box('library-queues'));
		await type(await screen.findByLabelText('Address'), 'https://photos.example');
		await type(await screen.findByLabelText('New API key'), 'a-long-enough-key');
		await fireEvent.click(await button('Add it'));
		await screen.findByRole('link', { name: 'library-queues' });
		await fireEvent.click(await box('library-resume'));
		await waitFor(() => expect(said()).toContain('plugin_library_key, stored'));
		expect(screen.queryByLabelText('New API key')).toBeNull();
	});

	it('offers to replace what stayed when it went back, where there is nothing to add', async () => {
		// In the first file everything was picked.
		const plugin = heating()!;
		const first = JSON.parse(plugin.file);
		delete first.content.monitors;
		plugin.file = JSON.stringify(first, null, 2);
		await lookAt('https://heating.example/heating-1.1.0.json');
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		cleanup();
		request('heating-status')!.description = 'My own words.';
		open('heating');
		await screen.findByRole('heading', { name: 'Heating 1.1.0' });
		await fromMenu('Go back to 1.0.0');
		await fireEvent.click(await button('Go back to 1.0.0'));
		await screen.findByRole('heading', { name: 'What you kept' });
		await fireEvent.click(await button('Replace it'));
		await screen.findByText('Choose what to replace first.');
		await fireEvent.click(screen.getByRole('radio', { name: /Replace it/ }));
		await fireEvent.click(await button('Replace it'));
		await waitFor(() => expect(request('heating-status')!.description).toContain('its pressure.'));
	});

	it('leads to each request, and not to the top of a long page', async () => {
		open('heating');
		const link = await screen.findByRole('link', { name: 'heating-status' });
		expect(link.getAttribute('href')).toMatch(/responder\/tools#request-heating-status$/);
	});

	it('switches it off, so that nothing of it counts', async () => {
		open('heating');
		await fireEvent.click(await screen.findByRole('switch'));
		await screen.findByText("It's switched off");
		expect(heating()!.enabled).toBe(false);
		expect(demo.world.db.runbooks.find((r) => r.slug === 'heating-cold')!.paused).toBe(true);
	});

	it('removes it with what nobody changed, and says what stayed', async () => {
		const book = demo.world.db.runbooks.find((r) => r.slug === 'heating-cold')!;
		book.body += 'Mine.';
		open('heating');
		await screen.findByRole('heading', { name: 'Heating 1.0.0' });
		await fromMenu('Remove');
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('This deletes heating-status.');
		expect(dialog.textContent!.replaceAll(/\s+/g, ' ')).toContain('The runbook “The heating stays cold” stays, because');
		await fireEvent.click(within(dialog).getByRole('button', { name: 'Remove plugin' }));
		await waitFor(() => expect(heating()).toBeUndefined());
		expect(request('heating-status')).toBeUndefined();
		expect(demo.world.db.runbooks.find((r) => r.id === book.id)!.plugin).toBeUndefined();
	});

	it('only opens for an admin, while the list is for everybody who can sign in', async () => {
		demo.stop();
		demo = await signInToDemo('usr_tom');
		open('heating');
		await screen.findByText(/needs the admin role/i);
		cleanup();
		render(Plugins);
		await screen.findByText('Heating');
	});
});

it("a draft is only counted in once somebody takes over what they've read", async () => {
	const book = demo.world.db.runbooks.find((r) => r.slug === 'heating-cold')!;
	page.params = { id: book.id };
	render(ConfirmHost);
	render(Runbook);
	await fireEvent.click(await button('Take it over'));
	await waitFor(() => expect(demo.world.find(demo.world.db.runbooks, book.id).draft).toBe(false));
	await waitFor(() => expect(document.activeElement?.textContent).toBe('The heating stays cold'));
	expect(demo.world.db.audit.some((entry) => entry.action === 'runbook.adopt')).toBe(true);
});

describe('app reports from a plugin', () => {
	it('shows the schedule and rules, and needs the request', async () => {
		await lookAt('https://tools.example/library-2.0.0.json');
		const monitor = await box('Paused photo queues');
		expect(monitor.checked).toBe(true);
		expect(said()).toContain('Sends library-queues every 30 minutes without asking, once you turn it on.');
		expect(said()).toContain('"isPaused" is "true"');
		expect(said()).toContain('Look for a failed job');
		await fireEvent.click(await box('library-queues'));
		expect(monitor.disabled).toBe(true);
		expect(monitor.checked).toBe(false);
		expect(said()).toContain('Pick the request library-queues');
	});

	it('keeps long values and spaces in the reading rules', async () => {
		const prefix = 'x'.repeat(180);
		await lookAtEdited((text) => text.replace('"true"', `"${prefix}  production", "${prefix}  staging"`));
		const preview = await screen.findByText(/Counts each entry/);
		expect(preview.classList.contains('whitespace-pre-wrap')).toBe(true);
		expect(preview.textContent).toContain(`"active" is one of "${prefix}  production" and "${prefix}  staging"`);
		expect(preview.textContent).toContain('Recognises the same problem by "code".');
	});

	async function addReport() {
		open('heating');
		await fireEvent.click(await box('Heating faults'));
		await fireEvent.click(await button('Add it'));
		const link = await screen.findByRole('link', { name: 'Heating faults' });
		const m = demo.world.db.monitors.find((m) => m.name === 'Heating faults')!;
		expect(m.enabled).toBe(false);
		expect(m.config.request).toBe('heating-status');
		expect(link.getAttribute('href')).toBe('/app/signals/monitors/' + m.id);
		return m;
	}

	it('warns before deleting the checks and removes the report before the request', async () => {
		const m = await addReport();
		m.enabled = true;
		await fromMenu('Remove');
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('all their problem checks');
		expect(dialog.textContent).toContain('One that was part of an incident stays, turned off, and so does its request.');
		expect(dialog.textContent).not.toContain('heating-status stays');
		await fireEvent.click(await button('Remove plugin'));
		await waitFor(() => expect(heating()).toBeUndefined());
		expect(request('heating-status')).toBeUndefined();
		expect(demo.world.db.monitors.some((r) => r.id === m.id)).toBe(false);
		expect(demo.world.db.checks.some((c) => c.id === m.checkId)).toBe(false);
		await waitFor(() => expect(goto).toHaveBeenLastCalledWith('/app/settings/plugins'));
	});

	it('keeps a request that a changed report sends after both leave the file', async () => {
		const m = await addReport();
		m.enabled = true;
		m.config.help = 'My instructions.';
		cleanup();
		await lookAtEdited((text) => {
			const next = JSON.parse(text);
			delete next.content.monitors;
			delete next.content.requests;
			return JSON.stringify(next, null, 2);
		});
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		cleanup();
		open('heating');
		await fromMenu('Remove');
		const dialog = await screen.findByRole('dialog');
		expect(dialog.textContent).toContain('heating-status stays, because the monitor Heating faults sends it.');
		expect(dialog.textContent).not.toMatch(/This deletes [^.]*heating-status/);
		await fireEvent.click(await button('Remove plugin'));
		await waitFor(() => expect(heating()).toBeUndefined());
		expect(request('heating-status')).toBeTruthy();
		await waitFor(() => expect(goto).toHaveBeenLastCalledWith('/app/settings/plugins'));
	});

	it('names the request that a report sends after going back', async () => {
		const plugin = heating()!;
		const first = JSON.parse(plugin.file);
		first.content.requests.push({ ...first.content.requests[0], name: 'heating-extra' });
		plugin.file = JSON.stringify(first);
		open('heating');
		for (const name of ['heating-extra', 'Heating faults']) await fireEvent.click(await box(name));
		await fireEvent.click(await button(/^Add/));
		await screen.findByRole('link', { name: 'Heating faults' });
		cleanup();
		await lookAtEdited((text) => {
			const next = { ...JSON.parse(text), content: structuredClone(first.content) };
			next.content.monitors[0].request = 'heating-extra';
			for (const r of next.content.requests) r.description = 'Newer.';
			return JSON.stringify(next);
		});
		await button('Update to 1.1.0');
		for (const r of screen.queryAllByRole('radio', { name: /Replace it/ })) await fireEvent.click(r);
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(goto).toHaveBeenCalled());
		expect(demo.world.db.monitors.find((m) => m.name === 'Heating faults')!.config.request).toBe('heating-extra');
		cleanup();
		open('heating');
		await fromMenu('Go back to 1.0.0');
		const dialog = await screen.findByRole('alertdialog');
		expect(dialog.textContent).toContain('the monitor Heating faults sends heating-status as it was before');
		expect(dialog.textContent).not.toContain('sends heating-extra');
	});

	it('leaves a running report unticked and explains what replacing it would do', async () => {
		const m = await addReport();
		m.enabled = true;
		const local = request('heating-status')!;
		local.url = 'https://boiler.example/status';
		cleanup();
		await lookAt('https://heating.example/heating-1.1.0.json');
		const group = await screen.findByRole('group', { name: /Heating faults/ });
		expect(within(group).getByRole<HTMLInputElement>('radio', { name: /Keep the one/ }).checked).toBe(true);
		expect(said()).toContain('by the new rules at once');
		expect(group.closest('li')!.textContent).toContain('GET https://boiler.example/status');
		await fireEvent.click(within(group).getByRole('radio', { name: /Replace it/ }));
		local.url = 'https://boiler.example/changed';
		await fireEvent.click(await button('Update to 1.1.0'));
		await waitFor(() => expect(said()).toContain('GET https://boiler.example/changed'));
		expect(toast.list.map((t) => t.text)).toContain('The request heating-status changed meanwhile. Look at the plugin again.');
		expect(goto).not.toHaveBeenCalled();
		expect(m.intervalSeconds).toBe(1800);
	});
});
