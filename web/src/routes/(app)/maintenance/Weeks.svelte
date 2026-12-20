<!--
  The coming weeks at a glance. Pressing a day shows what's planned then, with a way to plan something
  on it, so it works the same with a finger, a mouse and a keyboard.
-->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Maintenance } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { calendar, type CalendarDay, dayKey, firstWeekday, timeRange } from '#lib/config/schedule.ts';
	import { dayName, plural } from '#lib/format.ts';
	import { Button, Status } from '#lib/ui/index.ts';

	let { windows, onplan }: { windows: readonly Maintenance[]; onplan: (day: Date) => void } = $props();

	const weeks = $derived(calendar(windows, slowClock.now, 5, firstWeekday(navigator.language)));
	let picked = $state<string>();
	const day = $derived(weeks.flat().find((d) => d.key === (picked ?? dayKey(slowClock.now)))!);
	/** The first day in the table and the first of a month say which month it is. */
	const monthOf = (cell: CalendarDay, week: number) =>
		cell.date.getDate() === 1 || (week === 0 && cell === weeks[0]![0])
			? cell.date.toLocaleDateString(undefined, { month: 'short' })
			: '';
	// The name of a button has to start with what it shows, for people who press it by voice.
	const shownAs = (cell: CalendarDay, week: number) => [cell.date.getDate(), monthOf(cell, week)].filter(Boolean).join(' ');
</script>

<table class="w-full table-fixed border-collapse" aria-label="The next weeks">
	<thead>
		<tr>
			{#each weeks[0]! as { date, key } (key)}
				<th scope="col" class="pb-1.5 text-left text-sm font-normal text-ink-2">
					{date.toLocaleDateString(undefined, { weekday: 'short' })}
				</th>
			{/each}
		</tr>
	</thead>
	<tbody>
		{#each weeks as week, i (week[0]!.key)}
			<tr>
				{#each week as cell (cell.key)}
					{const on = $derived(cell.key === day.key)}
					<td class="border border-line p-0">
						<button
							type="button"
							aria-pressed={on}
							aria-label="{shownAs(cell, i)}, {dayName(cell.date, slowClock.now)}, {cell.windows.length
								? plural(cell.windows.length, 'window')
								: 'nothing planned'}"
							onclick={() => (picked = cell.key)}
							class={[
								'flex h-14 w-full flex-col items-start justify-between p-1.5 text-left focus-visible:outline-offset-[-3px]',
								on ? 'bg-ink text-ground' : 'hover:bg-hover',
								cell.when === 'past' && !on && 'text-ink-3',
								cell.when === 'today' && !on && 'bg-surface'
							]}
						>
							<span
								class={[
									'sign figures text-lg leading-none whitespace-nowrap',
									cell.when === 'today' && 'underline underline-offset-4'
								]}
							>
								{cell.date.getDate()}{#if monthOf(cell, i)}{' '}<span class="text-sm">{monthOf(cell, i)}</span>{/if}
							</span>
							{#if cell.windows.length}
								<span class={['flex h-1.5 w-full gap-0.5', on ? 'text-ground' : 'text-work']}>
									{#each cell.windows.slice(0, 3) as window (window.id)}
										<span class={['flex-1 border border-current', window.status !== 'completed' && 'bg-current']}></span>
									{/each}
								</span>
							{/if}
						</button>
					</td>
				{/each}
			</tr>
		{/each}
	</tbody>
</table>

<div class="mt-4" aria-live="polite">
	<h3 class="text-lg">{dayName(day.date, slowClock.now)}</h3>
	{#each day.windows as window (window.id)}
		<p class="mt-1.5">
			<a href={resolve(`maintenance/${window.id}`)} class="link font-semibold">
				{window.title}
			</a>
			<span class="block text-ink-2">
				{timeRange(window)}
				<Status group="maintenanceStatus" value={window.status} class="ml-1" />
			</span>
		</p>
	{:else}
		<p class="mt-1 text-ink-2">Nothing {day.when === 'past' ? 'was planned' : 'planned'}.</p>
	{/each}
	{#if day.when !== 'past'}
		<Button size="small" needs="responder" class="mt-3" onclick={() => onplan(day.date)}>Plan something on this day</Button>
	{/if}
</div>
