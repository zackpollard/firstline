<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { resolve } from '$app/paths';
	import type { Maintenance } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { loadChecks, loadMaintenance } from '#lib/config/load.ts';
	import { agenda, standing, timeRange } from '#lib/config/schedule.ts';
	import { names } from '#lib/data/index.ts';
	import { dayName, listed } from '#lib/format.ts';
	import { Button, Empty, Loadable, PageHeader, Section, Sheet, Status } from '#lib/ui/index.ts';
	import { extend, finishNow } from './actions.ts';
	import MaintenanceForm from './MaintenanceForm.svelte';
	import Progress from './Progress.svelte';
	import Weeks from './Weeks.svelte';

	const maintenance = loadMaintenance();
	const checks = loadChecks();

	/** The open form, and the day it starts with. */
	let planning = $state.raw<{ day?: Date }>();
	let everything = $state(false);
	const SHOWN = 8;

	const heldBy = (window: Maintenance) =>
		(checks.data ?? []).filter((c) => c.suppressedBy === window.id && c.state === 'firing' && !c.muted);
	const affected = (window: Maintenance) => listed(window.componentIds.map(names.component), 4);
</script>

{#snippet actions()}
	<Button look="primary" icon={Plus} needs="responder" onclick={() => void (planning = {})}>Plan maintenance</Button>
{/snippet}

<PageHeader
	title="Maintenance"
	lede="Planned work. While it runs, what it affects opens no incidents and pages nobody."
	{actions}
/>

{#snippet entry(window: Maintenance)}
	<a href={resolve(`maintenance/${window.id}`)} class="link font-semibold">
		{window.title}
	</a>
	<p class="text-ink-2">
		<span class="figures">{timeRange(window)}</span>, {affected(window)}{window.public ? '' : ', not announced'}
	</p>
{/snippet}

<Loadable from={maintenance} rows={6}>
	{#snippet children(list)}
		{const { active, days, months } = $derived(agenda(list))}
		{const past = $derived(months.flatMap((m) => m.windows))}
		<!-- Phones get the calendar between what's ahead and what's over; wide screens have it beside both. -->
		<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-[minmax(0,1fr)_24rem] lg:grid-rows-[auto_1fr]">
			<div class="min-w-0 space-y-10">
				{#if active.length}
					<Section title="Under way">
						<ul class="divide-y divide-line border-t border-line">
							{#each active as window (window.id)}
								<li class="py-4">
									<a href={resolve(`maintenance/${window.id}`)} class="link sign text-xl">
										{window.title}
									</a>
									<p class="mt-1 mb-3 text-ink-2">{affected(window)}{window.public ? '' : ', not announced'}</p>
									<Progress {window} />
									<div class="mt-3 flex flex-wrap gap-2">
										<Button
											size="small"
											needs="responder"
											onclick={() => void finishNow(window, heldBy(window)).then(() => maintenance.refresh())}
										>
											Finish now
										</Button>
										<Button
											size="small"
											needs="responder"
											onclick={async () => {
												await extend(window, 30);
												await maintenance.refresh();
											}}
										>
											30 minutes longer
										</Button>
									</div>
								</li>
							{/each}
						</ul>
					</Section>
				{/if}

				<Section title="Coming up">
					{#if days.length}
						<ol class="border-t border-line">
							{#each days as day (day.key)}
								<li
									class="grid grid-cols-[4.5rem_minmax(0,1fr)] gap-x-4 border-b border-line py-4 sm:grid-cols-[6rem_minmax(0,1fr)]"
								>
									<div>
										<p class="sign text-4xl figures">{day.date.getDate()}</p>
										<p class="text-sm text-ink-2">
											{day.date.toLocaleDateString(undefined, { weekday: 'short' })}, {day.date.toLocaleDateString(undefined, {
												month: 'short'
											})}
										</p>
									</div>
									<ul class="space-y-4 self-center">
										{#each day.windows as window (window.id)}
											<li>
												{@render entry(window)}
												<p class="text-sm text-ink-2">{standing(window, slowClock.now)}</p>
											</li>
										{/each}
									</ul>
								</li>
							{/each}
						</ol>
					{:else}
						<Empty title="Nothing planned">
							Plan work before you start it, so the alerts it causes don't wake anyone, and visitors know it's on purpose.
						</Empty>
					{/if}
				</Section>
			</div>

			<Section title="Calendar" class="lg:col-start-2 lg:row-span-2 lg:row-start-1">
				<Weeks windows={list} onplan={(day) => (planning = { day })} />
			</Section>

			{#if past.length}
				<Section title="Earlier" count={past.length}>
					<ul class="border-t border-line">
						{#each everything ? past : past.slice(0, SHOWN) as window (window.id)}
							<li class="flex flex-wrap items-baseline justify-between gap-x-6 gap-y-1 border-b border-line py-3">
								<div class="min-w-0">
									{@render entry(window)}
									<p class="text-sm text-ink-2">{dayName(window.startsAt, slowClock.now)}</p>
								</div>
								<p class="text-sm max-sm:w-full">
									<Status group="maintenanceStatus" value={window.status} />
									{#if window.status === 'completed'}<span class="ml-1.5 text-ink-2">
											{standing(window, slowClock.now).toLowerCase()}
										</span>{/if}
								</p>
							</li>
						{/each}
					</ul>
					{#if !everything && past.length > SHOWN}
						<Button class="mt-4" onclick={() => void (everything = true)}>Show all {past.length}</Button>
					{/if}
				</Section>
			{/if}
		</div>
	{/snippet}
</Loadable>

<Sheet bind:open={() => !!planning, (open) => !open && (planning = undefined)} title="Plan maintenance">
	<MaintenanceForm
		day={planning?.day}
		others={maintenance.data ?? []}
		ondone={() => {
			planning = undefined;
			void maintenance.refresh();
		}}
		oncancel={() => (planning = undefined)}
	/>
</Sheet>
