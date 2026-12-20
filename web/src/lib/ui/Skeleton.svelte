<!-- Stands in for rows that are loading. It waits a moment first, so quick loads don't flicker. -->
<script lang="ts">
	let { rows = 5 }: { rows?: number } = $props();
</script>

<div role="status" class="[animation:fade_.3s_.25s_backwards]">
	<span class="sr-only">Loading</span>
	{#each { length: rows }, i (i)}
		<div class="flex items-center gap-4 border-b border-line py-3.5" aria-hidden="true">
			<div class="size-4 rounded-sm bg-sunken"></div>
			<div class="h-3.5 rounded-sm bg-sunken" style:width="{[38, 52, 31, 46, 27][i % 5]}%"></div>
		</div>
	{/each}
</div>
