<script lang="ts">
	import { onMount } from 'svelte';
	import { resolve } from '$app/paths';
	import { session } from '#lib/session.svelte.ts';
	import { api, call, versionOf, ifMatch, explain, type GitHubApp } from '#lib/api/index.ts';
	import { Button, Section } from '#lib/ui/index.ts';
	let { install = false }: { install?: boolean } = $props();
	let app = $state.raw<GitHubApp>(),
		message = $state('Checking with GitHub…');
	onMount(async () => {
		if (!session.can('admin')) {
			message = 'Only an admin can connect GitHub.';
			return;
		}
		const query = new URLSearchParams(location.search);
		try {
			if (install) {
				const installation = Number(query.get('installation_id'));
				if (!Number.isSafeInteger(installation) || installation <= 0) {
					message = 'GitHub did not provide an installation. Return to Connected tools and try installing again.';
					return;
				}
				const { response } = await api.GET('/api/v1/github-app');
				app = await call(
					api.POST('/api/v1/github-app/install', { params: { header: ifMatch(versionOf(response)) }, body: { installation } })
				);
				message = 'GitHub confirmed the installation for ' + app.account + '. Choose the app when connecting a repository.';
			} else {
				app = await call(
					api.POST('/api/v1/github-app/convert', { body: { state: query.get('state') ?? '', code: query.get('code') ?? '' } })
				);
				message = app.name + ' is connected. Choose the repositories it can access.';
			}
		} catch (error) {
			message = explain(error) + ' Return to Connected tools and try again.';
		}
	});
</script>

<Section title="GitHub">
	<p class="mb-4 wrap-anywhere" role="status">{message}</p>
	<div class="flex flex-wrap items-center gap-4">
		{#if app && !install}<Button look="primary" href={app.server + '/apps/' + app.slug + '/installations/new'}>
				Install it on your repositories
			</Button>{/if}
		<a class="link" href={resolve('responder/tools')}>Back to Connected tools</a>
	</div>
</Section>
