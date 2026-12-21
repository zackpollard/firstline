<script lang="ts">
	import { api, ApiError, call, sameSession, ifMatch, versionOf, explain, type GithubAccess } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { Button, Section, Input, Field, Loadable, confirm } from '#lib/ui/index.ts';
	import type { AppAdvice } from './RepositoryForm.svelte';
	let { advice = $bindable() }: { advice?: AppAdvice } = $props();
	const app = resource(
		async (signal) => {
			const { data, response } = await api.GET('/api/v1/github-app', { signal });
			return { ...data!, version: versionOf(response) };
		},
		{ on: ['settings.changed'] }
	);
	let read = $state(true),
		changes = $state(false),
		organisation = $state(''),
		server = $state(''),
		name = $state('');
	let access = $state.raw<GithubAccess>(),
		gone = $state(false),
		message = $state(''),
		deleted = $state('');
	let settings = $derived(
		app.data?.slug
			? app.data.server + (app.data.organisation ? '/organizations/' + app.data.owner : '') + '/settings/apps/' + app.data.slug
			: ''
	);
	const installed = $derived(!gone && !!(app.data?.installation || app.data?.managed));
	const can = $derived(
		access && {
			read: /^(read|write)$/.test(access.permissions['contents'] ?? ''),
			change: access.permissions['actions'] === 'write'
		}
	);
	const does = $derived.by(() => {
		if (can?.read)
			return can.change
				? 'Reads repositories and starts change workflows.'
				: "Reads repositories, but can't start change workflows.";
		return can?.change
			? "Starts change workflows, but can't read repositories."
			: "Can't read repositories or start change workflows yet.";
	});
	function advise(use: string, allowed: boolean | undefined, permission: string) {
		if (!installed) return 'Install it on your repositories first. ' + use;
		if (allowed === false)
			return `It can't do this yet. Give it ${permission} access in its settings on GitHub, then approve that for the installation.`;
		return allowed ? 'Recommended. ' + use : use;
	}
	$effect(() => {
		advice = app.data?.id
			? {
					read: advise('Read only this repository.', can?.read, 'Contents read'),
					change: advise('Start workflows only in this repository.', can?.change, 'Actions write')
				}
			: undefined;
	});
	let checked = '';
	$effect(() => {
		const current = app.data;
		if (current && current.revision !== checked) {
			access = undefined;
			gone = false;
			checked = current.revision;
			if (current.installation || current.managed) void check();
		}
	});
	async function check() {
		const revision = app.data?.revision;
		message = 'Checking GitHub access…';
		try {
			const result = await call(api.POST('/api/v1/github-app/check'));
			if (app.data?.revision === revision) {
				access = result;
				gone = false;
				message = 'GitHub confirmed access.';
			}
		} catch (error) {
			if (app.data?.revision !== revision) return;
			access = undefined;
			gone = error instanceof ApiError && 'installation' in error.fields;
			message = explain(error);
		}
	}
	async function start() {
		const active = sameSession();
		message = 'Opening GitHub…';
		try {
			const result = await call(api.POST('/api/v1/github-app/manifest', { body: { read, changes, organisation, server, name } }));
			if (!active()) return;
			// All of this has to end within an hour, so an interrupted handover isn't picked up much later.
			sessionStorage.setItem('github-manifest', JSON.stringify({ ...result, expires: Date.now() + 600_000 }));
			location.assign('/app/github.html');
		} catch (error) {
			message = explain(error);
		}
	}
	function disconnect() {
		const version = app.data!.version,
			link = settings;
		return confirm({
			title: 'Disconnect GitHub?',
			body: 'Firstline will forget the key. Repositories using the app will lose access. Delete the app on GitHub too.',
			action: 'Disconnect GitHub',
			danger: true,
			run: async () => {
				await call(api.POST('/api/v1/github-app/disconnect', { params: { header: ifMatch(version) }, body: {} }));
				await app.refresh();
				access = undefined;
				deleted = link;
				message = 'GitHub disconnected.';
			}
		});
	}
</script>

<Section
	class="mt-10"
	title="GitHub"
	help="Use a GitHub App to read repositories or start approved workflows without renewing personal tokens."
>
	<Loadable from={app} rows={2}>
		{#snippet children(current)}
			<div class="max-w-2xl space-y-4 wrap-anywhere">
				{#if current.id}
					<p>
						<strong>{current.name || 'GitHub App ' + current.id}</strong> · {access?.account ||
							current.account ||
							current.owner ||
							current.server}
					</p>
					{#if installed}
						{#if access}
							<p>{does}</p>
							<details>
								<summary class="cursor-pointer font-semibold">
									{access.selection === 'all' ? 'All repositories' : 'Selected repositories'} ({access.repositories.length})
								</summary>
								<ul class="mt-2">
									{#each access.repositories as repo (repo)}<li>{repo}</li>{/each}
								</ul>
							</details>
						{/if}
					{:else if current.slug}
						<Button look="primary" href={current.server + '/apps/' + current.slug + '/installations/new'}>
							Install it on your repositories
						</Button>
					{:else}<p>Firstline checks access for each repository when it connects.</p>{/if}
					<div class="flex flex-wrap items-center gap-3">
						<Button onclick={check}>{installed ? 'Check access' : "I've installed it"}</Button>
						{#if settings}<a class="link" href={settings}>App settings on GitHub</a>{/if}
						{#if current.managed}<span>Managed by config files</span>{:else}<Button onclick={disconnect}>
								Disconnect GitHub
							</Button>{/if}
					</div>
				{:else}
					{#if deleted}<a class="link" href={deleted}>Delete the app on GitHub too</a>{/if}
					<div class="flex flex-wrap gap-x-6 gap-y-2">
						<label><input class="accent-ink" type="checkbox" bind:checked={read} /> Read repositories</label>
						<label><input class="accent-ink" type="checkbox" bind:checked={changes} /> Start change workflows</label>
					</div>
					<Field name="organisation" label="Organisation" optional help="Leave blank for your own account.">
						<Input bind:value={organisation} />
					</Field>
					<details>
						<summary class="cursor-pointer text-ink-2">App name and GitHub Enterprise Server</summary>
						<div class="mt-3 space-y-3">
							<Field name="name" label="App name" optional help="Up to 34 characters. Choose another if GitHub says it’s taken.">
								<Input bind:value={name} />
							</Field>
							<Field name="server" label="GitHub Enterprise Server address" optional>
								<Input type="url" placeholder="https://github.example.org" bind:value={server} />
							</Field>
						</div>
					</details>
					<Button look="primary" onclick={start}>Connect GitHub</Button>
				{/if}
			</div>
		{/snippet}
	</Loadable>
	<p class="mt-2 text-ink-2" role="status">{message}</p>
</Section>
