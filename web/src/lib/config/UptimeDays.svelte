<!--
  Ninety days of uptime that can be read day by day. Dragging along the bars or the arrow keys pick a
  day, and what happened then is written underneath, so nothing depends on hovering.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { resolve } from '$app/paths';
	import type { Uptime } from '#lib/api/index.ts';
	import { barDate, dayText, notableDay, percentText, uptimeSummary } from './uptime.ts';
	import UptimeBars from './UptimeBars.svelte';

	let { uptime }: { uptime: Uptime } = $props();

	let at = $state(untrack(() => notableDay(uptime.days)));
	const day = $derived(uptime.days[at]);
	const text = $derived(day ? `${barDate(day)}: ${dayText(day)}` : '');
	// The marker stays over its bar, but its words would run out of the picture near the ends.
	const place = $derived(((at + 0.5) / uptime.days.length) * 100);
</script>

<div class="flex items-baseline justify-between gap-4">
	<p><span class="sign figures text-3xl">{percentText(uptime.percent)}</span> <span class="text-ink-2">up</span></p>
	<p class="text-sm text-ink-2">Last {uptime.days.length} days</p>
</div>

{#if uptime.days.length}
	<div
		class="relative mt-3 rounded-sm has-focus-visible:outline-3 has-focus-visible:outline-offset-4 has-focus-visible:outline-call"
	>
		<UptimeBars days={uptime.days} label={uptimeSummary(uptime)} selected={at} class="h-14" />
		<input
			type="range"
			min="0"
			max={uptime.days.length - 1}
			bind:value={at}
			aria-label="Day"
			aria-valuetext={text}
			style:--thumb="{100 / uptime.days.length}%"
			class="days absolute inset-0 h-full w-full cursor-crosshair touch-pan-y appearance-none bg-transparent opacity-0"
		/>
	</div>
	<div class="relative mt-1 h-2 text-ink" aria-hidden="true">
		<span class="absolute top-0 -translate-x-1/2 border-x-5 border-b-6 border-x-transparent border-b-ink" style:left="{place}%"
		></span>
	</div>
	{#if day}
		<p class="mt-1 flex flex-wrap items-baseline gap-x-3">
			<span class="font-semibold">{barDate(day)}</span>
			<span>{dayText(day)}</span>
			{#each day.incidents ?? [] as number (number)}
				<a href={resolve(`incidents/${number}`)} class="link">#{number}</a>
			{/each}
		</p>
		<p class="mt-0.5 text-sm text-ink-3">Drag along the bars to read another day.</p>
	{/if}
{/if}

<style>
	/* As wide as a bar, so that the middle of the thumb is in the middle of its day. */
	.days::-webkit-slider-thumb {
		width: var(--thumb);
		height: 100%;
		appearance: none;
	}
	.days::-moz-range-thumb {
		width: var(--thumb);
		height: 100%;
		border: 0;
	}
</style>
