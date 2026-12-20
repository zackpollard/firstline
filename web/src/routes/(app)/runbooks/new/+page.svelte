<script lang="ts">
	import { untrack } from 'svelte';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { loadChecks } from '#lib/config/load.ts';
	import { shared } from '#lib/data/index.ts';
	import NeedsRole from '#lib/parts/NeedsRole.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { Loadable, PageHeader } from '#lib/ui/index.ts';
	import RunbookEditor from '../RunbookEditor.svelte';

	const checks = loadChecks();
	// "Write a runbook for it" on a component says which one.
	const slug = untrack(() => page.url.searchParams.get('component'));
	const about = $derived(shared.components.data?.find((c) => c.slug === slug));
</script>

<PageHeader
	title="New runbook"
	lede="What the responder, and anyone who gets paged, should know before they touch something."
	back={{ href: resolve('runbooks'), label: 'Runbooks' }}
/>
{#if session.can('responder')}
	<!-- The component's name is in the form from the start, so the list has to be here first. -->
	<Loadable from={shared.components}>
		{#snippet children()}
			<RunbookEditor
				{about}
				checks={checks.data ?? []}
				ondone={(made) => goto(resolve(`runbooks/${made.id}`), { replace: true })}
				oncancel={() => goto(resolve('runbooks'))}
			/>
		{/snippet}
	</Loadable>
{:else}
	<NeedsRole role="responder" what="Writing runbooks" />
{/if}
