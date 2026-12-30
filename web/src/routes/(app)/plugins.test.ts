import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/svelte';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { Integrations, Provider } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared, shared } from '#lib/data/shared.svelte.ts';
import ChannelList from '#lib/people/ChannelList.svelte';
import { signInToDemo } from '../../test-helpers.ts';
import Publishing from './settings/publishing/+page.svelte';
import Secrets from './settings/secrets/+page.svelte';
import Import from './signals/monitors/import/+page@(app).svelte';
import Sources from './signals/+page.svelte';

/** What a plugin says about itself, with a character that would turn the rest of a line around. */
const provider = (kind: string, name: string, more: Partial<Provider> = {}): Provider => ({
	...{ kind: `acme.${kind}`, name, description: 'Rings\u202e at night.', capabilities: [], fields: [], display: {} },
	plugin: { id: 'acme', name: 'Acme things', by: 'Acme', version: '1.0.0' },
	...more
});
const code = { name: 'code', label: 'Door code', type: 'text' as const, required: true };
const all: Integrations = {
	sources: [
		provider('bell', 'Acme bell', { display: { guide: { steps: [{ say: 'Press the bell.' }], test: { say: 'Listen.' } } } })
	],
	channels: [provider('siren', 'Acme siren', { fields: [code] })],
	stores: [provider('lockers', 'Acme lockers', { fields: [code] })],
	targets: [provider('wall', 'Acme wall', { fields: [{ ...code, name: 'path', label: 'Which wall' }] })],
	importers: [provider('notes', 'Acme notes', { fields: [code] })]
};
const none: Integrations = { sources: [], channels: [], stores: [], targets: [], importers: [] };

describe('what a plugin adds', () => {
	let demo: Awaited<ReturnType<typeof signInToDemo>>;
	let answer: () => Response;
	beforeEach(async () => {
		demo = await signInToDemo();
		answer = () => Response.json(all);
		const rest = globalThis.fetch;
		vi.stubGlobal('fetch', async (request: Request) => {
			if (request.url.endsWith('/api/v1/integrations')) return answer();
			const response = await rest(request);
			if (!request.url.endsWith('/channels/kinds')) return response;
			const { kind, name, description, fields } = all.channels[0]!;
			return Response.json([...(await response.json()), { kind, name, description, fields, canAck: false, available: true }]);
		});
		const { db } = demo.world;
		db.sources = [...db.sources, { ...db.sources.find((s) => s.kind === 'kuma')!, id: 'src_a', name: 'Door', kind: 'acme.bell' }];
		const mine = db.channels.find((c) => c.userId === 'usr_priya')!;
		db.channels = [{ ...mine, id: 'chn_a', name: 'Loud one', kind: 'acme.siren', enabled: true, lastError: '' }];
		db.catalog.secretStores = [{ name: 'keys', kind: 'acme.lockers', config: { code: '12' } }];
		db.settings.publish.targets = [{ id: 'copy', kind: 'acme.wall', path: 'north', enabled: true }];
	});
	afterEach(() => {
		cleanup();
		live.stop();
		clearShared();
		demo.stop();
	});
	const pages = [
		{ what: 'a source', show: () => render(Sources), row: 'Door', kind: 'Acme bell', missing: 'kind of source “acme.bell”' },
		{
			...{ what: 'a channel', show: () => render(ChannelList, { userId: 'usr_priya' }), row: 'Loud one' },
			...{ kind: 'Acme siren', missing: 'kind of channel “acme.siren”' }
		},
		{
			what: 'a store',
			show: () => render(Secrets),
			row: 'keys',
			kind: 'Acme lockers',
			missing: 'kind of secret store “acme.lockers”'
		},
		{
			...{ what: 'a place', show: () => render(Publishing), row: 'copy', kind: 'Acme wall' },
			...{ missing: 'kind of place to publish to “acme.wall”' }
		}
	];
	const rowOf = async (name: string) => (await screen.findAllByText(name))[0]!.closest<HTMLElement>('tr, li, .row')!;

	it.each(pages)('is in the list with who wrote it: $what', async ({ show, row, kind }) => {
		show();
		const element = await rowOf(row);
		await waitFor(() => expect(element.textContent).toContain(kind));
		expect(element.textContent).toContain('Plugin by Acme');
		expect(element.textContent).not.toMatch(/No plugin|this version/i);
	});

	it.each(pages)('is missed once its plugin is gone, and not before anybody knows: $what', async ({ show, row, missing }) => {
		answer = () => Response.json({ title: 'Try again', status: 500, detail: 'Try again' }, { status: 500 });
		show();
		const element = await rowOf(row);
		await waitFor(() => expect(shared.integrations.error).toBeTruthy());
		expect(element.textContent).not.toMatch(/No plugin|this version/i);
		answer = () => Response.json(none);
		await shared.integrations.refresh();
		await waitFor(() => expect(element.textContent).toContain(`No plugin here has the ${missing}.`));
	});

	/** Who wrote it is said before what it says about itself, and nothing in that is hidden. */
	const said = 'Plugin by Acme. Rings\\u{202e} at night.';

	it('can be chosen as a source, and says whose steps those are', async () => {
		render(Sources);
		await fireEvent.click(await screen.findByRole('button', { name: 'Connect a source' }));
		const choice = await screen.findByRole('radio', { name: /^Acme bell/ });
		expect(choice.closest('label')!.textContent).toContain(said);
		expect(screen.getAllByRole('radio').at(-1)).toBe(choice);
		await fireEvent.click(choice);
		await fireEvent.click(screen.getByRole('button', { name: 'Connect it' }));
		expect(await screen.findByText('Press the bell.')).toBeTruthy();
		expect(screen.getByText('Plugin by Acme, which also wrote these steps.')).toBeTruthy();
	});

	it('can be chosen as a channel', async () => {
		render(ChannelList, { userId: 'usr_priya' });
		const add = await screen.findByRole('button', { name: 'Add a channel' });
		await waitFor(() => expect((add as HTMLButtonElement).disabled).toBe(false));
		await fireEvent.click(add);
		const choice = await within(await screen.findByRole('dialog')).findByRole('button', { name: /^Acme siren/ });
		expect(choice.textContent!.replaceAll(/\s+/g, ' ')).toContain(said);
		await fireEvent.click(choice);
		expect(await screen.findByText(/^Plugin by Acme\. It gets what you enter here/)).toBeTruthy();
		expect(screen.getAllByText(/Plugin by Acme\. It gets/)).toHaveLength(1);
	});

	it('cannot be edited before its fields are here', async () => {
		answer = () => Response.json({ title: 'Try again', status: 500, detail: 'Try again' }, { status: 500 });
		render(Secrets);
		const edit = await within(await rowOf('keys')).findByRole('button', { name: /^Edit/ });
		expect(edit.textContent).toContain('Still loading what it asks for');
		answer = () => Response.json(all);
		await shared.integrations.refresh();
		await waitFor(() => expect(edit.textContent!.trim()).toBe('Edit'));
		await fireEvent.click(edit);
		expect((await screen.findByLabelText<HTMLInputElement>(/Door code/)).value).toBe('12');
	});

	it('can leave while somebody types, and the server has the last word', async () => {
		render(Secrets);
		await fireEvent.click(await screen.findByRole('button', { name: 'Connect a store' }));
		await fireEvent.click(await screen.findByRole('radio', { name: /^Acme lockers/ }));
		await fireEvent.input(await screen.findByLabelText(/Door code/), { target: { value: '1234' } });
		answer = () => Response.json(none);
		await shared.integrations.refresh();
		await waitFor(() => expect(screen.queryByRole('radio', { name: /^Acme lockers/ })).toBeNull());
		expect((screen.getByLabelText(/Door code/) as HTMLInputElement).value).toBe('1234');
	});

	it('can be chosen as a store, a place and a tool to move from, and says who gets what is entered', async () => {
		render(Secrets);
		await fireEvent.click(await screen.findByRole('button', { name: 'Connect a store' }));
		await fireEvent.click(await screen.findByRole('radio', { name: /^Acme lockers/ }));
		expect(await screen.findByText('Plugin by Acme. It gets what you enter here.')).toBeTruthy();
		expect(screen.getByLabelText(/Door code/)).toBeTruthy();
		cleanup();

		render(Publishing);
		await fireEvent.click(await screen.findByRole('button', { name: 'Add a place' }));
		await fireEvent.click(await screen.findByRole('radio', { name: /^Acme wall/ }));
		expect(await screen.findByText('Plugin by Acme. It gets what you enter here.')).toBeTruthy();
		cleanup();

		render(Import);
		expect((await screen.findByRole('radio', { name: /^Acme notes/ })).closest('label')!.textContent).toContain(said);
	});
});
