import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../test-helpers.ts';
import Named from './Named.svelte';
import { whyNotFrom } from './runners.ts';

let demo: Awaited<ReturnType<typeof signInToDemo>>;
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	toast.list = [];
	document.body.innerHTML = '';
});

const catalog = () => demo.world.db.catalog;
const button = (name: string, n = 0) => screen.findAllByRole('button', { name }).then((all) => all[n]!);
const press = async (name: string, n = 0) => (await button(name, n)).click();
const pick = async (label: RegExp, value: string) => fireEvent.change(await screen.findByLabelText(label), { target: { value } });
const closed = (name: string) => waitFor(() => expect(screen.queryByRole('button', { name })).toBeNull(), { timeout: 5000 });
const chosen = (label: RegExp) => (screen.getByLabelText(label) as HTMLSelectElement).selectedOptions[0]!.textContent;
const settled = () => new Promise((done) => setTimeout(done, 50));

/** Holds back the answers to some requests until each is let go. */
function hold(path: string) {
	const waiting: (() => void)[] = [];
	const inner = globalThis.fetch;
	vi.stubGlobal('fetch', async (request: Request) => {
		if (new URL(request.url).pathname.endsWith(path) && request.method !== 'GET')
			await new Promise<void>((go) => void waiting.push(go));
		return inner(request);
	});
	return { waiting, inner };
}

it('saves a request exactly as it was when nothing in it changes', async () => {
	demo = await signInToDemo();
	const before = {
		...catalog().requests[0]!,
		method: 'POST',
		headers: { Authorization: 'Token {{secret.storage_token}}', 'X-Pair': '{{secret.storage_token}}/{{secret.storage_token}}' },
		body: '{ "account": 9007199254740993,\n\t"amount": 1.0 }',
		args: { place: { description: 'Where', values: ['London, UK', ' west ', ''] }, job: { description: 'Job', pattern: 'a,b' } }
	};
	catalog().requests[0] = structuredClone(before);
	render(Named);
	await press('Edit');
	await press('Save request');
	await closed('Save request');
	expect(catalog().requests[0]).toEqual(before);
	cleanup();

	render(Named, { secrets: true, stored: ['spare'] });
	await press('Allow a secret');
	await pick(/^Stored secret/, 'spare');
	await press('Save access');
	await closed('Save access');
	expect(catalog().secrets.map((s) => s.name)).toEqual(['storage_token', 'plugin_heating_token', 'spare']);
	expect(catalog().requests[0]).toEqual(before);
});

it('says in words what a header holds, and keeps typed text out of one that signs in', async () => {
	demo = await signInToDemo();
	render(Named);
	await press('Edit');
	await screen.findByLabelText(/^What it holds/);
	expect(chosen(/^What it holds/)).toBe('Bearer, then storage_token');
	expect([...(screen.getByLabelText(/^What it holds/) as HTMLSelectElement).options].map((o) => o.textContent)).toEqual([
		'Bearer, then storage_token',
		'Basic, then storage_token',
		'storage_token alone',
		'Other text, then storage_token'
	]);
	expect(document.body.textContent).not.toContain('{{secret.');
	await pick(/^What it holds/, 'after');
	await fireEvent.input(await screen.findByLabelText('Text before the secret'), { target: { value: 'Token ' } });
	await press('Save request');
	await closed('Save request');
	expect(catalog().requests[0]!.headers).toEqual({ Authorization: 'Token {{secret.storage_token}}' });

	await press('Edit', 1);
	const name = await screen.findByLabelText('Header name');
	await fireEvent.input(name, { target: { value: 'X-Odd' } });
	await pick(/^What it holds/, 'text');
	await fireEvent.input(await screen.findByLabelText('Text'), { target: { value: 'typed-credential' } });
	await fireEvent.input(name, { target: { value: 'authorization' } });
	await waitFor(() => expect(screen.queryByLabelText('Text')).toBeNull());
	await pick(/^Secret/, '');
	await press('Save request');
	await waitFor(() => expect(JSON.stringify(toast.list)).toContain('Pick a secret for the header authorization.'));
	expect(JSON.stringify(catalog())).not.toContain('typed-credential');
});

it('never puts what was typed as text before a secret', async () => {
	demo = await signInToDemo();
	catalog().requests[0]!.headers = { 'X-Odd': '' };
	render(Named);
	await press('Edit');
	const name = await screen.findByLabelText('Header name');
	await fireEvent.input(await screen.findByLabelText('Text'), { target: { value: 'typed-credential' } });
	await fireEvent.input(name, { target: { value: 'Authorization' } });
	await pick(/^Secret/, 'storage_token');
	await pick(/^What it holds/, 'after');
	expect((await screen.findByLabelText<HTMLInputElement>('Text before the secret')).value).toBe('');
	await fireEvent.input(screen.getByLabelText('Text before the secret'), { target: { value: 'Token ' } });
	await pick(/^What it holds/, 'Bearer');
	await pick(/^What it holds/, 'after');
	await press('Save request');
	await closed('Save request');
	expect(catalog().requests[0]!.headers).toEqual({ Authorization: 'Token {{secret.storage_token}}' });
});

it('tries a request that lists a value twice', async () => {
	demo = await signInToDemo();
	catalog().requests[0]!.args = { place: { description: 'Where', values: ['east', 'east', 'west'] } };
	render(Named);
	await press('Try it');
	await screen.findByText('place · Where');
	expect(await button('Send once')).toBeTruthy();
});

it('says what a refused login means and which key to look at', async () => {
	demo = await signInToDemo();
	const inner = globalThis.fetch;
	const answer = (output: string) =>
		vi.stubGlobal('fetch', async (request: Request) =>
			request.url.endsWith('/try') ? Response.json({ output }) : inner(request)
		);
	catalog().requests[0]!.headers = { Authorization: 'Bearer {{secret.storage_token}}' };
	render(Named);
	await press('Try it');
	answer('HTTP 401 in 12 ms\n{}');
	await press('Send once');
	await waitFor(() =>
		expect(screen.getByRole('status').textContent).toMatch(/refused the login. Check storage_token under Secrets/)
	);
	answer('HTTP 200 in 401 ms\n{}');
	await press('Send once');
	await waitFor(() => expect(screen.getByRole('status').textContent).toContain('HTTP 200'));
	expect(screen.getByRole('status').textContent).not.toContain('login');
});

it('goes to the request that a link leads to, once', async () => {
	const scroll = vi.spyOn(Element.prototype, 'scrollIntoView');
	demo = await signInToDemo();
	const { name } = catalog().requests[1]!;
	location.hash = `#request-${name}`;
	try {
		render(Named);
		await waitFor(() => expect(scroll).toHaveBeenCalledOnce());
		expect((scroll.mock.contexts[0] as Element).querySelector('strong')?.textContent).toBe(name);
		catalog().requests = structuredClone(catalog().requests);
		demo.world.publish('settings.changed');
		await new Promise((done) => setTimeout(done, 400));
		expect(scroll).toHaveBeenCalledOnce();
	} finally {
		location.hash = '';
		scroll.mockRestore();
	}
});

it('never shows a late answer under another request', async () => {
	demo = await signInToDemo();
	const { waiting } = hold('/try');
	render(Named);
	await press('Try it');
	await press('Send once');
	await waitFor(() => expect(waiting.length).toBe(1));
	await press('Close');
	await closed('Send once');
	await press('Try it', 1);
	await button('Send once');
	waiting[0]!();
	await settled();
	expect(screen.getByRole('status').textContent.trim()).toBe('');
	await press('Send once');
	await waitFor(() => expect(waiting.length).toBe(2));
	waiting[1]!();
	await waitFor(() => expect(screen.getByRole('status').textContent).toContain('Status: complete'));
});

it('leaves a form open when an earlier save finishes', async () => {
	demo = await signInToDemo();
	const { waiting } = hold('/requests');
	render(Named);
	await press('Edit');
	await press('Save request');
	await waitFor(() => expect(waiting.length).toBe(1));
	await press('Close');
	await closed('Save request');
	await press('Edit', 1);
	const name = (await screen.findAllByLabelText<HTMLInputElement>('Name'))[0]!;
	await fireEvent.input(name, { target: { value: 'half-typed' } });
	waiting[0]!();
	await settled();
	expect(name.isConnected && name.value).toBe('half-typed');
});

it('connects a store from what its kind asks for, and says whose keys it lists', async () => {
	demo = await signInToDemo();
	const store = (name: string) => ({
		name,
		kind: 'infisical',
		config: { address: 'https://keys.example', projectId: 'jobs', folder: '/' }
	});
	catalog().secretStores = [store('first'), store('second')];
	const { waiting } = hold('/test');
	render(Named, { secrets: true });
	expect((await screen.findAllByText('Infisical · https://keys.example · jobs · /')).length).toBe(2);
	await press('Test login', 0);
	await press('Test login', 1);
	await waitFor(() => expect(waiting.length).toBe(2));
	waiting[1]!();
	await screen.findByRole('dialog', { name: 'Keys in second' });
	waiting[0]!();
	await settled();
	expect(screen.getByRole('dialog', { name: 'Keys in second' }).textContent).toContain('DEPLOY_READ\nQUEUE_READ');
	await press('Close');

	await press('Connect a store');
	expect((await screen.findByLabelText<HTMLInputElement>(/^Address/)).value).toBe('https://app.infisical.com');
	expect((await screen.findByRole('region', { name: 'Steps' })).textContent).toContain('Universal Auth');
	for (const [label, value] of Object.entries({
		Name: 'third',
		'Project ID': 'jobs',
		Environment: 'prod',
		'Client ID': 'who',
		'Client secret': 'typed-login'
	}))
		await fireEvent.input(screen.getByLabelText(label), { target: { value } });
	await press('Save store');
	await closed('Save store');
	expect(catalog().secretStores[2]).toEqual({
		name: 'third',
		kind: 'infisical',
		config: { address: 'https://app.infisical.com', projectId: 'jobs', environment: 'prod', folder: '/' },
		askForKeys: false
	});

	await screen.findByText('third');
	await press('Allow a secret');
	await pick(/^Source/, 'third');
	expect((await screen.findByLabelText('Key in the store')).getAttribute('aria-describedby')).toBe('key-help');
	expect(document.getElementById('key-help')!.textContent).toContain('QUEUE_READ');
});

it('asks for what the chosen kind of store needs, and explains its keys', async () => {
	demo = await signInToDemo();
	render(Named, { secrets: true });
	await press('Connect a store');
	await fireEvent.click(await screen.findByRole('radio', { name: /1Password/ }));
	expect((await screen.findByRole('region', { name: 'Steps' })).textContent).toContain('op connect token create');
	expect(screen.queryByLabelText('Project ID')).toBeNull();
	expect(screen.getByLabelText<HTMLInputElement>('Address').value).toBe('');
	for (const [label, value] of Object.entries({
		Name: 'vault',
		Address: 'http://connect.example:8080',
		'Access token': 'typed-login'
	}))
		await fireEvent.input(screen.getByLabelText(label), { target: { value } });
	await press('Save store');
	await closed('Save store');
	expect(catalog().secretStores.at(-1)).toEqual({
		name: 'vault',
		kind: 'onepassword',
		config: { address: 'http://connect.example:8080' },
		askForKeys: false
	});
	await screen.findByText('1Password · http://connect.example:8080');
	await press('Allow a secret');
	await pick(/^Source/, 'vault');
	await screen.findByLabelText('Secret reference in the store');
	expect(document.getElementById('key-help')!.textContent).toContain('Firstline/Queue/password');
});

it('lets the responder ask for any key in one store, and only while its switch is on', async () => {
	demo = await signInToDemo();
	const [keys] = catalog().secretStores;
	catalog().secretStores = [
		{ ...keys!, askForKeys: undefined },
		{ ...keys!, name: 'other' }
	];
	render(Named, { secrets: true });
	const said = 'The responder may ask for any key, one use at a time';
	expect(await screen.findAllByText(said)).toHaveLength(1);
	const flip = async (on: boolean) => {
		await press('Edit', 0);
		const box = await screen.findByRole<HTMLInputElement>('switch', { name: /^The responder may ask for any key in here/ });
		expect(box.checked).toBe(!on);
		await fireEvent.click(box);
		await press('Save store');
		await closed('Save store');
	};
	await flip(true);
	expect(catalog().secretStores.map((s) => s.askForKeys)).toEqual([true, true]);
	await waitFor(() => expect(screen.getAllByText(said)).toHaveLength(2));
	await flip(false);
	expect(catalog().secretStores.map((s) => s.askForKeys)).toEqual([false, true]);
	await waitFor(() => expect(screen.getAllByText(said)).toHaveLength(1));
});

it("shows what's wrong with a store beside the field, and keeps the login of one that changes", async () => {
	demo = await signInToDemo();
	const config = { address: 'https://keys.example', projectId: 'jobs', environment: 'prod', folder: '/' };
	catalog().secretStores = [{ name: 'keys', kind: 'infisical', config }];
	const answer = globalThis.fetch;
	const sent: unknown[] = [];
	vi.stubGlobal('fetch', async (request: Request) => {
		if (request.method !== 'PUT') return answer(request);
		sent.push((await request.json()).secretStores[0].config);
		const errors = [{ location: 'body.clientSecret', message: 'is required' }];
		return Response.json({ status: 422, detail: 'clientSecret: is required', errors }, { status: 422 });
	});
	render(Named, { secrets: true });
	await press('Edit', 0);
	await screen.findByText(/^Leave the login blank to keep it/);
	expect(screen.queryByRole('region', { name: 'Steps' })).toBeNull();
	expect(screen.queryByRole('radio')).toBeNull();
	await press('Save store');
	await waitFor(() => expect(screen.getByLabelText(/^Client secret/).getAttribute('aria-invalid')).toBe('true'));
	expect(sent).toEqual([{ ...config, clientId: '', clientSecret: '' }]);
});

it('says where a request is sent from, and what is wrong with that runner', async () => {
	demo = await signInToDemo();
	render(Named);
	await screen.findAllByText('Sent from atlas');
	await press('Edit', 2);
	const from = await screen.findByLabelText<HTMLSelectElement>('Sent from');
	await waitFor(() => expect([...from.options].map((o) => o.textContent)).toEqual(['This server', 'atlas', 'juno', 'vega']));
	expect(from.value).toBe('atlas');
	const problem = () => screen.queryByRole('alert')?.textContent?.trim();
	expect(problem()).toBeUndefined();
	const address = screen.getByLabelText('Fixed address');
	for (const [typed, said] of [
		['http://photos:2284/api/jobs', "atlas doesn't list http://photos:2284. Add it under requests in runner.yaml on that host."],
		[
			'https://photos:2283/api/jobs',
			"atlas doesn't list https://photos:2283. Add it under requests in runner.yaml on that host."
		],
		['http://PHOTOS:2283/{queue}?a={b}', undefined],
		['http://', undefined]
	] as const) {
		await fireEvent.input(address, { target: { value: typed } });
		await waitFor(() => expect(problem()).toBe(said));
	}
	await fireEvent.input(address, { target: { value: 'http://photos:2283/api/jobs' } });
	await pick(/^Sent from/, 'vega');
	await waitFor(() => expect(problem()).toBe("vega is offline. This request can't be sent until it's back."));
	const vega = demo.world.db.runners.find((r) => r.name === 'vega')!;
	vega.online = true;
	demo.world.publish('runner.changed', null, vega.id);
	await waitFor(() => expect(problem()).toBe('The runner on vega is too old to send requests. Update it.'));
	await press('Save request');
	await closed('Save request');
	expect(catalog().requests[2]).toMatchObject({ name: 'photos-jobs', runner: 'vega' });

	await screen.findByText('Sent from vega');
	await press('Edit', 2);
	await pick(/^Sent from/, '');
	expect(problem()).toBeUndefined();
	await press('Save request');
	await closed('Save request');
	expect(JSON.stringify(catalog().requests[2])).not.toContain('runner');
});

it('warns about a secret that a runner cannot be given', () => {
	const tools = (commandSecrets: boolean) => [
		{
			name: 'http_request',
			class: 'platform' as const,
			description: '',
			schema: {},
			requests: ['http://app:8080'],
			commandSecrets
		}
	];
	const host = { name: 'web-1', online: true, revokedAt: null };
	expect(whyNotFrom('web-1', 'http://app:8080/x', true, [{ ...host, tools: tools(true) }])).toBeUndefined();
	expect(whyNotFrom('web-1', 'http://app:8080/x', false, [{ ...host, tools: tools(false) }])).toBeUndefined();
	expect(whyNotFrom('web-1', 'http://app:8080/x', true, [{ ...host, tools: tools(false) }])).toMatch(
		/isn't connected over HTTPS/
	);
	expect(whyNotFrom('web-1', 'http://app:8080/x', false, [{ ...host, revokedAt: '2026-01-01', tools: [] }])).toBe(
		"There's no runner named web-1."
	);
});
