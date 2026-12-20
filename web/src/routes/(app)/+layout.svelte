<script lang="ts">
	import { refreshAll } from '$app/navigation';
	import Shell from '#lib/shell/Shell.svelte';
	import Mark from '#lib/shell/Mark.svelte';
	import Problem from '#lib/ui/Problem.svelte';

	let { data, children } = $props();

	// Someone waiting for the server to come back shouldn't have to keep pressing a button.
	$effect(() => {
		if (!data.unreachable) return;
		const timer = setInterval(() => void refreshAll(), 5_000);
		return () => clearInterval(timer);
	});
</script>

<svelte:head>
	{#if data.unreachable}<title>Can't reach Firstline</title>{/if}
</svelte:head>

{#if data.unreachable}
	<main class="mx-auto max-w-xl px-6 pt-[18dvh]">
		<Mark class="size-10" />
		<Problem error={data.unreachable} retry={refreshAll} />
		<p class="text-ink-2">This page tries again every few seconds.</p>
	</main>
{:else}
	<Shell>{@render children()}</Shell>
	<!-- The mode is known when building, so this and what it imports aren't in the real thing. -->
	{#if import.meta.env.MODE === 'demo'}
		{#await import('#demo/DemoMenu.svelte') then { default: DemoMenu }}<DemoMenu />{/await}
	{/if}
{/if}
