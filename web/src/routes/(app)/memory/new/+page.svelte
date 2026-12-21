<script lang="ts">
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { session } from '#lib/session.svelte.ts';
	import NeedsRole from '#lib/parts/NeedsRole.svelte';
	import { PageHeader } from '#lib/ui/index.ts';
	import Editor from '../Editor.svelte';
</script>

<PageHeader title="New memory" back={{ href: resolve('memory'), label: 'Memory' }} />
{#if session.can('responder')}
	<Editor
		slug={page.url.searchParams.get('component')}
		ondone={(m) => goto(resolve(`memory/${m.id}`), { replace: true })}
		oncancel={() => goto(resolve('memory'))}
	/>
{:else}<NeedsRole role="responder" what="Writing memories" />{/if}
