<!-- The browser tab's title, led by how many things need this person. `PageHeader` includes it. -->
<script lang="ts">
	import { needs } from '#lib/needs/needs.svelte.ts';

	let { title }: { title: string } = $props();
	const count = $derived(needs.count);
</script>

<svelte:head>
	<title>{count ? `(${count}) ` : ''}{title} · Firstline</title>
</svelte:head>
