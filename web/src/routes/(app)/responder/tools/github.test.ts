import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/svelte';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import page from '../../../../../static/github.html?raw';
import script from '../../../../../static/github.js?raw';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import { signInToDemo } from '../../../../test-helpers.ts';
import Tools from './+page.svelte';

let demo: Awaited<ReturnType<typeof signInToDemo>>;
beforeEach(async () => (demo = await signInToDemo()));
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
	demo.stop();
	sessionStorage.clear();
	document.body.innerHTML = '';
});

/** Answers a call to the GitHub App instead of the demo. */
function answer(operation: string, body: unknown, status = 200) {
	const others = globalThis.fetch;
	vi.stubGlobal('fetch', (request: Request) =>
		request.url.endsWith('/github-app/' + operation) ? Promise.resolve(Response.json(body, { status })) : others(request)
	);
}
const access = (permissions: Record<string, string>) => ({
	account: 'harbour',
	permissions: { metadata: 'read', ...permissions },
	repositories: ['harbour/deploy'],
	selection: 'selected'
});
async function choices() {
	(await screen.findByRole('button', { name: 'Connect a repository' })).click();
	await fireEvent.click(await screen.findByRole('switch', { name: 'Let the responder propose changes' }));
	return screen.getAllByRole('radio', { name: /^The GitHub App/ }).map((radio) => radio.closest('label')!.textContent!);
}

it.each([
	[{ contents: 'read', actions: 'write' }, 'Reads repositories and starts change workflows.', [/Recommended/, /Recommended/]],
	[{ contents: 'read' }, "Reads repositories, but can't start change workflows.", [/Recommended/, /Actions write access/]],
	[{ actions: 'write' }, "Starts change workflows, but can't read repositories.", [/Contents read access/, /Recommended/]],
	[
		{ actions: 'read' },
		"Can't read repositories or start change workflows yet.",
		[/Contents read access/, /Actions write access/]
	]
])('says what an app with %j can do, and recommends it only for that', async (permissions, sentence, help) => {
	answer('check', access(permissions));
	render(Tools);
	expect(await screen.findByText(sentence)).toBeTruthy();
	expect(screen.queryByText(/metadata/)).toBeNull();
	const shown = await choices();
	help.forEach((text, i) => {
		expect(shown[i]).toMatch(text);
		if (text.source !== 'Recommended') expect(shown[i]).not.toMatch(/Recommended/);
	});
});

it("doesn't recommend an app before it's installed", async () => {
	demo.world.db.githubApp.installation = 0;
	render(Tools);
	await screen.findByRole('link', { name: 'Install it on your repositories' });
	for (const text of await choices()) expect(text).toMatch(/Install it on your repositories first/);
});

it('finds an installation when the way back from GitHub was lost', async () => {
	demo.world.db.githubApp.installation = 0;
	answer('check', access({ actions: 'write' }));
	render(Tools);
	expect(screen.queryByText('GitHub confirmed access.')).toBeNull();
	await fireEvent.click(await screen.findByRole('button', { name: "I've installed it" }));
	expect(await screen.findByText('GitHub confirmed access.')).toBeTruthy();
});

it('offers to install the app again once its installation is gone', async () => {
	const lost = 'the app isn’t installed any more';
	answer('check', { detail: lost, errors: [{ location: 'body.installation', message: lost }] }, 422);
	render(Tools);
	expect((await screen.findByRole('link', { name: 'Install it on your repositories' })).getAttribute('href')).toBe(
		'https://github.com/apps/firstline-demo/installations/new'
	);
	for (const text of await choices()) expect(text).toMatch(/Install it on your repositories first/);
});

it('keeps the installation when GitHub only refuses to answer', async () => {
	answer('check', { detail: 'rate limit', errors: [{ location: 'body.github', message: 'rate limit' }] }, 422);
	render(Tools);
	expect(await screen.findByText(/^Rate limit/i)).toBeTruthy();
	expect(screen.queryByRole('link', { name: 'Install it on your repositories' })).toBeNull();
	for (const text of await choices()) expect(text).not.toMatch(/Recommended|first/);
});

const address = 'https://git.example.invalid/organizations/harbour/settings/apps/new?state=example';
/** Loads the page that hands over to GitHub, and returns what it posted. */
function handOver() {
	const posted: { to: string; manifest: string }[] = [];
	vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (this: HTMLFormElement) {
		posted.push({ to: this.action, manifest: String(new FormData(this).get('manifest')) });
	});
	document.body.innerHTML = new DOMParser().parseFromString(page, 'text/html').body.innerHTML;
	try {
		new Function(script)();
	} catch {
		/* As a browser does, the page stays as it is. */
	}
	return posted;
}
async function start() {
	demo.world.db.githubApp.id = 0;
	answer('manifest', { address, manifest: '{"name":"Example"}' });
	render(Tools);
	(await screen.findByRole('button', { name: 'Connect GitHub' })).click();
	await waitFor(() => expect(sessionStorage.length).toBe(1));
	cleanup();
}

it('posts the manifest once, to the address that Firstline made', async () => {
	await start();
	expect(handOver()).toEqual([{ to: address, manifest: '{"name":"Example"}' }]);
	vi.restoreAllMocks();
	expect(handOver()).toEqual([]);
	expect(document.body.textContent).toMatch(/Start a new connection from Connected tools/);
});

it('posts nothing when the handover was interrupted for too long', async () => {
	await start();
	const later = Date.now() + 11 * 60_000;
	vi.spyOn(Date, 'now').mockReturnValue(later);
	expect(handOver()).toEqual([]);
	expect(sessionStorage.length).toBe(0);
	expect(document.body.textContent).toMatch(/Start a new connection from Connected tools/);
});

it('says how to go on when it cannot read what was left for it', () => {
	sessionStorage.setItem('github-manifest', '{');
	expect(handOver()).toEqual([]);
	expect(document.body.textContent).toMatch(/start (a new connection|again) from Connected tools/i);
});
