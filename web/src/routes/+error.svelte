<script lang="ts">
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import Mark from '#lib/shell/Mark.svelte';
	import Button from '#lib/ui/Button.svelte';

	const missing = $derived(page.status === 404);
</script>

<svelte:head><title>{missing ? "There's nothing here" : 'This page broke'} · Firstline</title></svelte:head>
<main class="mx-auto max-w-xl px-6 pt-[18dvh]">
	<Mark class="size-10" />
	<h1 class="mt-8 text-3xl">{missing ? "There's nothing here" : 'This page broke'}</h1>
	<p class="mt-2 mb-6 text-ink-2">
		{missing
			? 'The link is wrong, or what it pointed to was deleted.'
			: 'Reload it. If it happens again, the browser console has the details.'}
	</p>
	<Button look="primary" href={resolve('')}>Go to the overview</Button>
</main>
