<!--
  A component's history, one bar a day. Trouble stands out by height as well as colour: a good day is a
  low tick, a degraded one is taller and an outage fills the whole height.
-->
<script lang="ts">
	import type { DayUptime } from '#lib/api/index.ts';

	interface Props {
		days: readonly DayUptime[];
		/** What it shows, in words. */
		label: string;
		/** Dims every other day. */
		selected?: number | undefined;
		class?: string;
	}
	let { days, label, selected, class: classes = '' }: Props = $props();

	const looks = {
		none: { height: 8, fill: 'var(--line)' },
		operational: { height: 38, fill: 'var(--ok)' },
		maintenance: { height: 55, fill: 'var(--work)' },
		degraded: { height: 72, fill: 'var(--warn)' },
		outage: { height: 100, fill: 'var(--bad)' }
	};
</script>

<svg
	viewBox="0 0 {days.length * 10} 100"
	preserveAspectRatio="none"
	role="img"
	aria-label={label}
	class={['block w-full', classes]}
>
	{#each days as day, i (day.date)}
		{const look = $derived(looks[day.hasData ? day.worst : 'none'])}
		<rect
			x={i * 10 + 1}
			width="8"
			y={100 - look.height}
			height={look.height}
			fill={look.fill}
			opacity={selected === undefined || selected === i ? 1 : 0.45}
		/>
	{/each}
</svg>
