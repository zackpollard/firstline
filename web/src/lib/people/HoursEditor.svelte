<!-- Weekly hours as a list of "these days, from, until", with the resulting week drawn below. Put it in a `<Field group>`. -->
<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import X from '@lucide/svelte/icons/x';
	import type { HoursWindow } from '#lib/api/index.ts';
	import { Button, Choice, IconButton, Input } from '#lib/ui/index.ts';
	import { provideField } from '#lib/ui/form.svelte.ts';
	import HoursWeek from './HoursWeek.svelte';
	import { overnight, week } from './hours.ts';

	interface Props {
		value: HoursWindow[];
		/** They're somebody else's, so the words are about them and not about you. */
		theirs?: boolean;
	}
	let { value = $bindable(), theirs = false }: Props = $props();
	provideField(undefined);

	const usual: HoursWindow[] = [
		{ days: [1, 2, 3, 4, 5], start: '08:00', end: '22:00' },
		{ days: [0, 6], start: '09:00', end: '23:00' }
	];
	let kept = usual;

	function toggle(window: HoursWindow, day: number) {
		window.days = window.days.includes(day) ? window.days.filter((d) => d !== day) : [...window.days, day].sort();
	}
	function addMore() {
		const free = week.map((d) => d.day as number).filter((day) => !value.some((w) => w.days.includes(day)));
		value.push({ days: free, start: '09:00', end: '17:00' });
	}
</script>

<Choice
	bind:value={
		() => (value.length ? 'set' : 'any'),
		(choice) => {
			if (choice === 'any') {
				kept = $state.snapshot(value);
				value = [];
			} else if (!value.length) value = structuredClone(kept);
		}
	}
	options={[
		{ value: 'any', label: 'Any time', help: `Every page reaches ${theirs ? 'them' : 'you'} at once, also at 3 in the morning.` },
		{
			value: 'set',
			label: 'Only in these hours',
			help: 'Outside them, a page that can wait goes to the next person. If everyone is off, it waits for whoever is back first.'
		}
	]}
/>

{#if value.length}
	<ul class="mt-4 space-y-5">
		{#each value as window, i (i)}
			<li class="flex flex-wrap items-center gap-x-4 gap-y-2.5">
				<div class="flex max-w-full" role="group" aria-label="Days of stretch {i + 1}">
					{#each week as { day, short, long } (day)}
						{const on = $derived(window.days.includes(day))}
						<button
							type="button"
							aria-pressed={on}
							title={long}
							onclick={() => toggle(window, day)}
							class={[
								'-ml-px min-h-9.5 w-11 min-w-0 border text-sm font-semibold first:ml-0 first:rounded-l-md last:rounded-r-md focus-visible:z-10 pointer-coarse:min-h-11 max-sm:w-[2.85rem] max-sm:shrink',
								on ? 'border-ink bg-ink text-ground' : 'border-line-strong bg-surface text-ink-2 hover:bg-hover'
							]}
						>
							{short}
						</button>
					{/each}
				</div>
				<div class="flex max-w-full items-center gap-2">
					<Input type="time" aria-label="From" bind:value={window.start} class="figures w-30! min-w-0" />
					<span class="text-ink-2">to</span>
					<Input
						type="time"
						aria-label="Until"
						bind:value={
							() => (window.end === '24:00' ? '00:00' : window.end),
							(end) => (window.end = end === '00:00' ? '24:00' : String(end ?? ''))
						}
						class="figures w-30! min-w-0"
					/>
					<IconButton icon={X} label="Remove this stretch" onclick={() => void value.splice(i, 1)} />
				</div>
				{#if !window.days.length}
					<p class="text-sm text-bad-text">Choose at least one day.</p>
				{:else if overnight(window)}
					<p class="text-sm text-ink-2">Until {window.end} the next morning.</p>
				{/if}
			</li>
		{/each}
	</ul>
	<div class="mt-4"><Button size="small" icon={Plus} onclick={addMore}>Add other days or times</Button></div>
	<div class="mt-5"><HoursWeek windows={value} /></div>
{/if}
