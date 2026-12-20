<!-- Signing in and first-run setup. The mark at full size is the one decoration in the console. -->
<script lang="ts">
	import Mark from '#lib/shell/Mark.svelte';

	let { children } = $props();
</script>

<div class="grid min-h-dvh md:grid-cols-[minmax(0,5fr)_minmax(26rem,6fr)]">
	<div
		class="relative overflow-hidden bg-[#12181a] text-[#f1f3f3] max-md:hidden [[data-theme=dark]_&]:bg-sunken"
		aria-hidden="true"
	>
		<Mark class="absolute top-[10dvh] left-[4%] h-[105dvh]" />
	</div>
	<main class="flex flex-col px-5 pt-[max(2.5rem,env(safe-area-inset-top))] pb-10 sm:px-10 md:justify-center lg:px-20">
		<div class="w-full max-w-md max-md:mx-auto">
			<Mark class="mb-8 size-14 md:hidden" />
			{@render children()}
		</div>
	</main>
</div>
