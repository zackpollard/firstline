<!-- A week of hours drawn as bars, one row a day, so gaps and overlaps show at a glance. -->
<script lang="ts">
	import type { HoursWindow } from '#lib/api/index.ts';
	import { dayBars, week } from './hours.ts';

	let { windows }: { windows: readonly HoursWindow[] } = $props();
	const marks = [0, 6, 12, 18, 24];
</script>

<div aria-hidden="true" class="max-w-lg select-none">
	{#each week as { day, short } (day)}
		<div class="flex items-center gap-3">
			<span class="w-8 shrink-0 text-sm text-ink-2">{short}</span>
			<div class="relative my-[3px] h-4 flex-1 bg-sunken">
				{#each dayBars(windows, day) as bar (bar.from)}
					<span class="absolute inset-y-0 bg-ink" style:left="{bar.from * 100}%" style:width="{(bar.to - bar.from) * 100}%"
					></span>
				{/each}
				{#each marks.slice(1, -1) as hour (hour)}
					<span class="absolute inset-y-0 w-px bg-ground/60" style:left="{(hour / 24) * 100}%"></span>
				{/each}
			</div>
		</div>
	{/each}
	<div class="relative mt-1 ml-11 h-4">
		{#each marks as hour (hour)}
			<span
				class="figures absolute text-xs text-ink-2 {hour === 0 ? '' : hour === 24 ? '-translate-x-full' : '-translate-x-1/2'}"
				style:left="{(hour / 24) * 100}%"
			>
				{String(hour).padStart(2, '0')}
			</span>
		{/each}
	</div>
</div>
