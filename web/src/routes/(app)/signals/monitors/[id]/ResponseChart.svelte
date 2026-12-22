<!--
  How long a monitor waited for its answers. The line is the average and the band behind it goes from the fastest
  to the slowest. Like the bars of uptime, dragging or the arrow keys pick a moment, and what happened then is
  written underneath.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { milliseconds, stepDates, stepText, together, topOf, type Step } from '#lib/config/history.ts';
	import { shortDate } from '#lib/format.ts';

	interface Props {
		steps: readonly Step[];
		/** "the last 7 days" */
		spoken: string;
	}
	let { steps, spoken }: Props = $props();

	const lastWithRuns = (list: readonly Step[]) => {
		const found = list.findLastIndex((s) => s.runs);
		return found === -1 ? list.length - 1 : found;
	};
	let at = $state(untrack(() => lastWithRuns(steps)));

	const step = $derived(steps[at]);
	const top = $derived(topOf(steps));
	const all = $derived(together(steps));
	const cut = $derived(Math.max(0, ...steps.map((s) => s.high ?? 0)) > top);
	const width = $derived(100 / steps.length);
	const place = $derived((at + 0.5) * width);
	const text = $derived(step ? `${stepDates(step)}: ${stepText(step)}` : '');

	const x = (i: number) => (i + 0.5) * width;
	const y = (ms: number) => 100 - (Math.min(ms, top) / top) * 100;

	/** Steps in a row that had answers. The line stops where there were none, so it doesn't claim anything about them. */
	const stretches = $derived.by(() => {
		const found: number[][] = [];
		steps.forEach((s, i) => {
			if (s.average === null) return;
			if (i && steps[i - 1]!.average !== null) found.at(-1)!.push(i);
			else found.push([i]);
		});
		return found;
	});
	// One by itself still needs some width to be seen.
	const line = $derived(
		stretches
			.map((part) => `M${part.map((i) => `${x(i)},${y(steps[i]!.average!)}`).join('L')}${part.length === 1 ? 'h0.01' : ''}`)
			.join('')
	);
	const band = $derived(
		stretches
			.map((part) => {
				const edge = (i: number, ms: number) => `${x(i)},${y(ms)}`;
				const over = part.map((i) => edge(i, steps[i]!.high!));
				const under = part.toReversed().map((i) => edge(i, steps[i]!.low!));
				return `M${[...over, ...under].join('L')}Z`;
			})
			.join('')
	);
	const summary = $derived(
		all.average === null
			? `No answers in ${spoken}`
			: `${milliseconds(all.average)} on average in ${spoken}, with ${all.failures} of ${all.runs} checks failed`
	);
</script>

<div class="flex flex-wrap items-baseline justify-between gap-x-4">
	<p>
		<span class="sign figures text-3xl">{all.average === null ? 'No answers' : milliseconds(all.average)}</span>
		<span class="text-ink-2">{all.average === null ? '' : 'on average'}</span>
	</p>
	<p class="text-sm text-ink-2">
		{all.failures ? `${all.failures.toLocaleString()} of ${all.runs.toLocaleString()} checks failed` : 'No failures'}
	</p>
</div>

<div class="mt-3 grid grid-cols-[minmax(0,1fr)_auto] gap-x-2">
	<div
		class="relative h-36 rounded-sm has-focus-visible:outline-3 has-focus-visible:outline-offset-4 has-focus-visible:outline-call"
	>
		<svg viewBox="0 0 100 100" preserveAspectRatio="none" class="absolute inset-0 h-full w-full" role="img" aria-label={summary}>
			{#each steps as s, i (s.from)}
				{#if s.runs && s.average === null}
					<rect x={i * width} y="0" {width} height="100" class="fill-bad-soft" />
				{/if}
			{/each}
			{#each [0, 50, 100] as level (level)}
				<path d="M0,{level}H100" class="stroke-line" vector-effect="non-scaling-stroke" />
			{/each}
			<path d={band} class="fill-ink/15" />
			<path
				d={line}
				fill="none"
				class="stroke-ink stroke-2 [stroke-linecap:round] [stroke-linejoin:round]"
				vector-effect="non-scaling-stroke"
			/>
			{#each steps as s, i (s.from)}
				{#if s.failures}<rect x={i * width + width * 0.1} y="94" width={width * 0.8} height="6" class="fill-bad" />{/if}
			{/each}
			<path d="M{place},0V100" class="stroke-line-strong" vector-effect="non-scaling-stroke" />
		</svg>
		{#if step && step.average !== null}
			<span
				class="absolute size-2.5 -translate-1/2 rounded-full border-2 border-ground bg-ink"
				style:left="{place}%"
				style:top="{y(step.average)}%"
				aria-hidden="true"
			></span>
		{/if}
		<input
			type="range"
			min="0"
			max={steps.length - 1}
			bind:value={at}
			aria-label="Time"
			aria-valuetext={text}
			style:--thumb="{width}%"
			class="steps absolute inset-0 h-full w-full cursor-crosshair touch-pan-y appearance-none bg-transparent opacity-0"
		/>
	</div>
	<div class="figures relative w-14 text-sm text-ink-2" aria-hidden="true">
		<span class="absolute top-0 -translate-y-1/2">{milliseconds(top)}</span>
		<span class="absolute top-1/2 -translate-y-1/2">{milliseconds(top / 2)}</span>
		<span class="absolute bottom-0 translate-y-1/2">0</span>
	</div>
	<div class="relative mt-1 h-2" aria-hidden="true">
		<span class="absolute top-0 -translate-x-1/2 border-x-5 border-b-6 border-x-transparent border-b-ink" style:left="{place}%"
		></span>
	</div>
</div>

{#if step}
	<p class="mt-1">
		<span class="mr-2 font-semibold">{stepDates(step)}</span>
		{stepText(step)}
	</p>
	<p class="mt-1 text-sm text-ink-3">
		The line is the average, and the band goes from the fastest answer to the slowest{cut ? ', cut off at the top' : ''}. Drag to
		read another time{steps[0] ? `, back to ${shortDate(new Date(steps[0].from))}` : ''}.
	</p>
{/if}

<style>
	/* As wide as a step, so that the middle of the thumb is in the middle of it. */
	.steps::-webkit-slider-thumb {
		width: var(--thumb);
		height: 100%;
		appearance: none;
	}
	.steps::-moz-range-thumb {
		width: var(--thumb);
		height: 100%;
		border: 0;
	}
</style>
