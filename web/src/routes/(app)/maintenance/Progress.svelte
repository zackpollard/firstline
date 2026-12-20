<!-- How far along work that's under way is, with the time it has left in words. -->
<script lang="ts">
	import type { Maintenance } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { dayKey, progress, standing } from '#lib/config/schedule.ts';
	import { clockTime, dateAndTime } from '#lib/format.ts';

	let { window }: { window: Maintenance } = $props();
	const from = $derived(window.startedAt ?? window.startsAt);
	const sameDay = $derived(dayKey(from) === dayKey(window.endsAt));
	const part = $derived(progress(window, slowClock.now));
</script>

<div class="max-w-xl">
	<div class="h-2.5 bg-sunken" aria-hidden="true"><div class="h-full bg-work" style:width="{part * 100}%"></div></div>
	<p class="figures mt-1.5 flex justify-between gap-4 text-sm text-ink-2">
		<span>{sameDay ? clockTime(from) : dateAndTime(from)}</span>
		<span class="font-semibold text-ink">{standing(window, slowClock.now)}</span>
		<span>{sameDay ? clockTime(window.endsAt) : dateAndTime(window.endsAt)}</span>
	</p>
</div>
