<script lang="ts">
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { Button, PageHeader } from '#lib/ui/index.ts';

	const missing = $derived(page.status === 404);
</script>

<PageHeader
	title={missing ? "There's nothing here" : 'This page broke'}
	lede={missing
		? 'The link is wrong, or what it pointed to was deleted.'
		: 'Reload it. If it happens again, the browser console has the details.'}
>
	{#snippet actions()}
		{#if !missing}<Button onclick={() => location.reload()}>Reload</Button>{/if}
		<Button look="primary" href={resolve('')}>Go to the overview</Button>
	{/snippet}
</PageHeader>
