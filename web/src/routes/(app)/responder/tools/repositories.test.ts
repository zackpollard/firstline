import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, expect, it, vi } from 'vitest';
import type { Repository } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { toast } from '#lib/ui/index.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import Tools from './+page.svelte';
import GitHubReturn from './GitHubReturn.svelte';

let demo: Awaited<ReturnType<typeof signInToDemo>>;
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	toast.list = [];
	document.body.innerHTML = '';
});
const fill = (name: RegExp, value: string) => fireEvent.input(screen.getByLabelText(name), { target: { value } });
const press = async (name: string) => (await screen.findByRole('button', { name })).click();
const choose = async (name: RegExp) => fireEvent.click(await screen.findByRole('radio', { name }));
const value = (name: RegExp) => (screen.getByLabelText(name) as HTMLInputElement).value;
async function edit(name: string) {
	render(Tools);
	await fireEvent.keyDown(await screen.findByRole('button', { name: `More for ${name}` }), { key: 'Enter' });
	(await screen.findByRole('menuitem', { name: 'Edit' })).click();
	await screen.findByLabelText(/^Address/);
}
/** What someone else saves meanwhile. */
const meanwhile = (changes: Partial<Repository>) => demo.world.patch(demo.world.db.repositories, 'repo_demo', changes);

it('asks for the credential that matches the address before saving a change', async () => {
	demo = await signInToDemo();
	const repository = demo.world.db.repositories[0]!;
	await edit('deploy');
	expect(screen.getByText(/A credential is saved/)).toBeTruthy();
	expect(screen.queryByLabelText('Token')).toBeNull();
	await fill(/^Address/, 'ssh://git@code.example.com/team/app.git');
	expect(screen.getByText('ssh-keyscan code.example.com')).toBeTruthy();
	expect(screen.getByLabelText(/^Host keys/)).toBeTruthy();
	await press('Save repository');
	expect(await screen.findByText('Enter a private key.')).toBeTruthy();
	await fill(/^Address/, 'https://code.example.com/team/app.git');
	expect(screen.queryByLabelText('Private key')).toBeNull();
	expect(screen.getByLabelText(/^Username/)).toBeTruthy();
	await press('Save repository');
	expect(await screen.findByText('Enter a token.')).toBeTruthy();
	expect(demo.world.db.repositories[0]!.url).toBe(repository.url);
	await fill(/^Address/, repository.url);
	await press('Change credential');
	await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('radio', { name: /^A token/ })));
});

it('takes a repository as public only when someone says so', async () => {
	demo = await signInToDemo();
	await edit('deploy');
	await fill(/^Address/, 'https://code.example.com/team/app.git');
	await press('Save repository');
	expect(await screen.findByText('Enter a token.')).toBeTruthy();
	expect(demo.world.db.repositories[0]!.public).toBe(false);
	await choose(/^No sign-in/);
	expect(screen.queryByLabelText('Token')).toBeNull();
	await press('Save repository');
	await waitFor(() => expect(demo.world.db.repositories[0]!.public).toBe(true));
	expect(demo.world.db.repositories[0]!.url).toBe('https://code.example.com/team/app.git');
	cleanup();
	await edit('deploy');
	expect((screen.getByRole('radio', { name: /^No sign-in/ }) as HTMLInputElement).checked).toBe(true);
	expect(screen.queryByText(/A credential is saved/)).toBeNull();
	await choose(/^A token/);
	await press('Save repository');
	expect(await screen.findByText('Enter a token.')).toBeTruthy();
});

it('edits what is on the server now, not what the list has', async () => {
	demo = await signInToDemo();
	render(Tools);
	const more = await screen.findByRole('button', { name: 'More for deploy' });
	meanwhile({ hidden: ['private*'] });
	await fireEvent.keyDown(more, { key: 'Enter' });
	(await screen.findByRole('menuitem', { name: 'Edit' })).click();
	await waitFor(() => expect(value(/^Hidden files/)).toBe('private*'));
});

it('keeps what was typed when someone else saved first, and says what saving replaces', async () => {
	demo = await signInToDemo();
	await edit('deploy');
	await fill(/^What's in it/, 'Photos');
	await fill(/^Hidden files/, 'secrets/*');
	meanwhile({ branch: 'stable', hidden: ['private*', 'vault/*'] });
	await press('Save repository');
	await screen.findByText(/Someone else changed this repository meanwhile/);
	expect(demo.world.db.repositories[0]!.hidden).toEqual(['private*', 'vault/*']);
	expect(value(/^Branch/)).toBe('main');
	await press('Load it again');
	const news = (await screen.findByText(/^Someone else changed:/)).closest('[tabindex]')!;
	expect(document.activeElement).toBe(news);
	expect([...news.querySelectorAll('li')].map((li) => li.textContent!.replace(/\s+/g, ' ').trim())).toEqual([
		'Branch: stable',
		'Hidden files: private*, vault/* Saving replaces this with yours.'
	]);
	expect([value(/^Branch/), value(/^What's in it/), value(/^Hidden files/)]).toEqual(['stable', 'Photos', 'secrets/*']);
	expect(screen.queryByRole('button', { name: 'Load it again' })).toBeNull();
	await press('Save repository');
	await waitFor(() =>
		expect(demo.world.db.repositories[0]!).toMatchObject({ branch: 'stable', description: 'Photos', hidden: ['secrets/*'] })
	);
});

it('never sends a credential to an address that someone else put in meanwhile', async () => {
	demo = await signInToDemo();
	const { url } = demo.world.db.repositories[0]!;
	await edit('deploy');
	await press('Change credential');
	await fill(/^Token$/, 'example');
	meanwhile({ url: 'https://elsewhere.example.com/app.git' });
	await press('Save repository');
	await press('Load it again');
	expect((await screen.findByText(/^Address:/)).textContent).toMatch(/Saving replaces this with yours/);
	expect([value(/^Address/), value(/^Token$/)]).toEqual([url, 'example']);
});

it('forgets a choice for another address once the saved one is back', async () => {
	demo = await signInToDemo();
	const { url } = demo.world.db.repositories[0]!;
	await edit('deploy');
	await fill(/^Address/, 'https://code.example.com/app.git');
	await choose(/^No sign-in/);
	await fill(/^Address/, url);
	expect(screen.getByText(/A credential is saved/)).toBeTruthy();
	meanwhile({ branch: 'stable' });
	await press('Save repository');
	await press('Load it again');
	await screen.findByText(/^Someone else changed:/);
	expect(screen.getByText(/A credential is saved/)).toBeTruthy();
	await press('Save repository');
	await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull());
	expect(demo.world.db.repositories[0]!.public).toBe(false);
});

it('says so when someone else replaced the credential, which nobody can see', async () => {
	demo = await signInToDemo();
	await edit('deploy');
	await press('Change credential');
	await fill(/^Token$/, 'example');
	const answer = globalThis.fetch;
	vi.stubGlobal('fetch', async (request: Request) => {
		if (request.method === 'PUT') return Response.json({ detail: 'changed' }, { status: 409 });
		const response = await answer(request);
		return new Response(response.body, { headers: { etag: `"${'ab'.repeat(32)}"` } });
	});
	await press('Save repository');
	await press('Load it again');
	const news = await screen.findByText(/^Credential:/);
	expect(news.textContent).toMatch(/A new one\s*Saving replaces this with yours/);
	expect(value(/^Token$/)).toBe('example');
});

it('warns that the credential may be new when something else changed too', async () => {
	demo = await signInToDemo();
	await edit('deploy');
	await fill(/^Name$/, 'ops');
	meanwhile({ branch: 'stable' });
	await press('Save repository');
	await press('Load it again');
	await screen.findByText(/^Branch:/);
	expect(screen.queryByText(/^Credential:/)).toBeNull(); // Saving leaves it alone.
	await press('Change credential');
	await fill(/^Token$/, 'example');
	meanwhile({ branch: 'next' });
	await press('Save repository');
	await press('Load it again');
	expect((await screen.findByText(/^Credential:/)).textContent).toMatch(/Perhaps a new one\s*Saving replaces this with yours/);
	// A public one has none to lose.
	meanwhile({ public: true });
	await press('Save repository');
	await press('Load it again');
	expect((await screen.findByText(/^Credential:/)).textContent).toMatch(/No sign-in/);
	meanwhile({ branch: 'stable' });
	await press('Save repository');
	await press('Load it again');
	await waitFor(() => expect(screen.queryByText(/^Credential:/)).toBeNull());
	meanwhile({ public: false });
	await press('Save repository');
	await press('Load it again');
	expect((await screen.findByText(/^Credential:/)).textContent).toMatch(/Saved\s*Saving replaces this with yours/);
});

it("shows the server's own reason when that isn't about the version", async () => {
	demo = await signInToDemo();
	await edit('deploy');
	demo.world.db.repositories[0]!.managed = true;
	await press('Save repository');
	await press('Load it again');
	await press('Save repository');
	expect(await screen.findByText(/This comes from your config files/)).toBeTruthy();
	expect(screen.queryByRole('button', { name: 'Load it again' })).toBeNull();
});

it('shows progress and the result when an admin tests a repository', async () => {
	demo = await signInToDemo();
	render(Tools);
	await press('Test deploy');
	expect(await screen.findByText(/Testing the connection/)).toBeTruthy();
	expect(await screen.findByText(/Connection worked/)).toBeTruthy();
	demo.world.db.repositories[0]!.branch = 'missing';
	await press('Test deploy');
	expect(await screen.findByText(/Connection test failed.*not found/)).toBeTruthy();
});

it('keeps a new repository when its first test fails', async () => {
	demo = await signInToDemo();
	demo.world.db.repositories = [];
	render(Tools);
	await press('Connect a repository');
	await screen.findByLabelText('Name');
	await fill(/^Name$/, 'photos');
	await fill(/^Address/, 'https://code.example.com/photos.git');
	await fill(/^Branch$/, 'missing');
	await fill(/^Token$/, 'example');
	await press('Save and test');
	expect(await screen.findByText(/Repository saved. Connection test failed/)).toBeTruthy();
	expect(demo.world.db.repositories[0]!).not.toHaveProperty('credential');
	expect(screen.getByRole('button', { name: 'Test photos' })).toBeTruthy();
});

it.each(['usr_tom', 'usr_mette'])('hides repositories from %s', async (user) => {
	demo = await signInToDemo(user);
	render(Tools);
	await screen.findByText('Storage');
	expect(screen.queryByRole('heading', { name: 'Repositories' })).toBeNull();
	expect(screen.queryByRole('heading', { name: 'GitHub' })).toBeNull();
});

it('allows testing a repository from files but leaves changes to the files', async () => {
	demo = await signInToDemo();
	demo.world.db.repositories[0]!.managed = true;
	render(Tools);
	expect(await screen.findByText('From files')).toBeTruthy();
	expect(screen.getByRole('button', { name: 'Test deploy' })).toBeTruthy();
	expect(screen.queryByRole('button', { name: 'More for deploy' })).toBeNull();
});

it('enables changes explicitly and never returns the workflow token', async () => {
	demo = await signInToDemo();
	await edit('deploy');
	expect(screen.queryByLabelText(/^Workflow token/)).toBeNull();
	await fireEvent.click(screen.getByRole('switch', { name: 'Let the responder propose changes' }));
	await fill(/^Workflow file/, 'apply.yml');
	await fill(/^Allowed paths/, ' apps/*/compose.yaml \n\nprobes/*.yaml');
	await press('Save repository');
	expect(await screen.findByText('Enter a workflow token for this address.')).toBeTruthy();
	await fill(/^Workflow token/, 'example');
	await press('Save repository');
	await waitFor(() =>
		expect(demo.world.db.repositories[0]?.changes).toEqual({
			branch: 'main',
			workflow: 'apply.yml',
			paths: ['apps/*/compose.yaml', 'probes/*.yaml']
		})
	);
	cleanup();
	await edit('deploy');
	expect(value(/^Workflow token/)).toBe('');
	await fill(/^Workflow token/, 'replacement');
	await fill(/^Address/, 'https://git.example.com/team/other.git');
	expect(value(/^Workflow token/)).toBe('');
	await choose(/^No sign-in/);
	await press('Save repository');
	expect(await screen.findByText('Enter a workflow token for this address.')).toBeTruthy();
});

it('leaves it to the server whether a code host needs a workflow token', async () => {
	demo = await signInToDemo();
	await edit('deploy');
	const sent: Request[] = [];
	const answer = globalThis.fetch;
	vi.stubGlobal('fetch', async (request: Request) => {
		if (request.method !== 'PUT') return answer(request);
		sent.push(request.clone());
		return Response.json(demo.world.db.repositories[0]);
	});
	await fill(/^Address/, 'https://code.example.invalid/app');
	await choose(/^No sign-in/);
	await fireEvent.click(screen.getByRole('switch', { name: 'Let the responder propose changes' }));
	await fill(/^Workflow file/, 'preview');
	await fill(/^Allowed paths/, '*.yaml');
	await press('Save repository');
	await waitFor(() => expect(sent).toHaveLength(1));
	expect((await sent[0]!.json()).changes).toEqual({ branch: 'main', workflow: 'preview', paths: ['*.yaml'] });
});

it('keeps a replacement workflow token with its address through a conflict', async () => {
	demo = await signInToDemo();
	const changes = { branch: 'main', workflow: 'apply.yml', paths: ['apps/*'] };
	meanwhile({ changes });
	const url = demo.world.db.repositories[0]!.url;
	await edit('deploy');
	await fill(/^Workflow token/, 'replacement');
	meanwhile({ url: 'https://elsewhere.example.com/team/repo.git', changes: { ...changes, branch: 'stable' } });
	await press('Save repository');
	await press('Load it again');
	await waitFor(() => expect(value(/^Branch for changes/)).toBe('stable'));
	expect([value(/^Address/), value(/^Workflow token/)]).toEqual([url, 'replacement']);
});

it('keeps a typed workflow token when someone else chose the GitHub App', async () => {
	demo = await signInToDemo();
	const changes = { branch: 'main', workflow: 'apply.yml', paths: ['apps/*'] };
	meanwhile({ changes });
	const answer = globalThis.fetch;
	const sent: Request[] = [];
	vi.stubGlobal('fetch', (request: Request) => {
		if (request.method === 'PUT') sent.push(request.clone());
		return answer(request);
	});
	await edit('deploy');
	await fill(/^Workflow token/, 'replacement');
	meanwhile({ changes: { ...changes, githubApp: true } });
	await press('Save repository');
	await press('Load it again');
	expect((await screen.findByText(/^Workflow credential:/)).textContent).toMatch(
		/The GitHub App\s*Saving replaces this with yours/
	);
	expect(screen.queryByText(/^Workflow token:/)).toBeNull(); // There's none left to replace.
	expect(value(/^Workflow token/)).toBe('replacement');
	await press('Save repository');
	await waitFor(() => expect(demo.world.db.repositories[0]!.changes).toEqual(changes));
	expect((await sent.at(-1)!.json()).changes.token).toBe('replacement');
});

it('follows someone else to the GitHub App when no token was typed', async () => {
	demo = await signInToDemo();
	const changes = { branch: 'main', workflow: 'apply.yml', paths: ['apps/*'] };
	meanwhile({ changes });
	await edit('deploy');
	await fill(/^What's in it/, 'Photos');
	meanwhile({ changes: { ...changes, githubApp: true } });
	await press('Save repository');
	await press('Load it again');
	expect((await screen.findByText(/^Workflow credential:/)).textContent).not.toMatch(/Saving replaces/);
	await press('Save repository');
	await waitFor(() =>
		expect(demo.world.db.repositories[0]!).toMatchObject({ description: 'Photos', changes: { githubApp: true } })
	);
});

it('keeps the workflow settings when only the description changes', async () => {
	demo = await signInToDemo();
	const changes = { branch: 'stable', workflow: 'apply.yml', paths: ['apps/*/compose.yaml', 'probes/*.yaml'] };
	meanwhile({ changes });
	const answer = globalThis.fetch;
	const sent: Request[] = [];
	vi.stubGlobal('fetch', (request: Request) => {
		if (request.method === 'PUT') sent.push(request.clone());
		return answer(request);
	});
	await edit('deploy');
	await fill(/^What's in it/, 'Photos and its database');
	await press('Save repository');
	await waitFor(() => expect(demo.world.db.repositories[0]!.description).toBe('Photos and its database'));
	expect(demo.world.db.repositories[0]!.changes).toEqual(changes);
	// Without a token, the server keeps the saved one.
	expect((await sent[0]!.json()).changes).toEqual(changes);
});

it('keeps the saved token at the same address and omits changes when disabled', async () => {
	demo = await signInToDemo();
	meanwhile({ changes: { branch: 'main', workflow: 'apply.yml', paths: ['apps/*'] } });
	await edit('deploy');
	await fill(/^Branch for changes/, 'stable');
	await press('Save repository');
	await waitFor(() => expect(demo.world.db.repositories[0]?.changes?.branch).toBe('stable'));
	cleanup();
	await edit('deploy');
	await fireEvent.click(screen.getByRole('switch', { name: 'Let the responder propose changes' }));
	await press('Save repository');
	await waitFor(() => expect(demo.world.db.repositories[0]?.changes).toBeUndefined());
});

it('uses the GitHub App separately for Git and workflows', async () => {
	demo = await signInToDemo();
	render(Tools);
	await screen.findByText('GitHub confirmed access.');
	await press('Connect a repository');
	await fill(/^Name/, 'example');
	await fill(/^Address/, 'https://github.com/harbour/deploy.git');
	await choose(/^The GitHub App Recommended. Read/);
	await fireEvent.click(screen.getByRole('switch', { name: 'Let the responder propose changes' }));
	await choose(/^The GitHub App Recommended. Start/);
	await fill(/^Workflow file/, 'apply.yml');
	await fill(/^Allowed paths/, 'deploy.yaml');
	expect(screen.queryByLabelText(/^Workflow token/)).toBeNull();
	await press('Save and test');
	await waitFor(() =>
		expect(demo.world.db.repositories.find((repo) => repo.name === 'example')).toMatchObject({
			githubApp: true,
			changes: { githubApp: true }
		})
	);
});

it('offers the manifest choices before connecting', async () => {
	demo = await signInToDemo();
	demo.world.db.githubApp.id = 0;
	render(Tools);
	await screen.findByRole('button', { name: 'Connect GitHub' });
	expect(screen.getByLabelText('Read repositories')).toBeTruthy();
	expect(screen.getByLabelText('Start change workflows')).toBeTruthy();
	await press('Connect a repository');
	expect(screen.queryByRole('radio', { name: /^The GitHub App/ })).toBeNull();
});

it('continues from creation to installation', async () => {
	demo = await signInToDemo();
	history.replaceState({}, '', '?code=example&state=example');
	render(GitHubReturn);
	expect((await screen.findByRole('link', { name: 'Install it on your repositories' })).getAttribute('href')).toBe(
		'https://github.com/apps/firstline-demo/installations/new'
	);
	cleanup();
	history.replaceState({}, '', '?installation_id=307');
	render(GitHubReturn, { install: true });
	expect(await screen.findByText(/GitHub confirmed the installation/)).toBeTruthy();
	history.replaceState({}, '', '/app/');
});
