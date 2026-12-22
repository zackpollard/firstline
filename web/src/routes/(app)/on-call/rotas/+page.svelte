<script lang="ts">
	import Pencil from '@lucide/svelte/icons/pencil';
	import Plus from '@lucide/svelte/icons/plus';
	import Trash2 from '@lucide/svelte/icons/trash-2';
	import { api, call, type OnCall, type Rota, type RotaOverride } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names } from '#lib/data/index.ts';
	import { onCall } from '#lib/people/on-call.svelte.ts';
	import RotaPlanner from '#lib/people/RotaPlanner.svelte';
	import { shiftLength, turnAt, type Turn } from '#lib/people/schedule.ts';
	import { dayIn, momentIn, timeIn, weekdayIn, zoneName } from '#lib/people/zoned.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Button, confirm, Empty, Loadable, Managed, Menu, PageTitle, Section, toast } from '#lib/ui/index.ts';
	import CoverDialog from './CoverDialog.svelte';
	import RotaDialog from './RotaDialog.svelte';

	const oncall = onCall();

	let editing = $state.raw<Rota>();
	let dialog = $state(false);
	function edit(rota: Rota | undefined) {
		editing = rota;
		dialog = true;
	}

	let covering = $state.raw<{ rota: Rota; turn: Turn }>();
	let covers = $state(false);
	function cover(rota: Rota, turn: Turn) {
		covering = { rota, turn };
		covers = true;
	}

	const remove = (rota: Rota, data: OnCall) => {
		const used = data.policies.filter((p) => p.steps.some((s) => s.targets.some((t) => t.kind === 'rota' && t.id === rota.id)));
		return confirm({
			title: `Delete the rota ${rota.name}?`,
			effects: [
				...used.map((p) => `The steps of “${p.name}” that page this rota will have nobody from it to page.`),
				"Cover that's planned for it is deleted too."
			],
			action: 'Delete rota',
			danger: true,
			run: async () => {
				await call(api.DELETE('/api/v1/rotas/{id}', { params: { path: { id: rota.id } } }));
				toast.ok(`${rota.name} deleted.`);
				await oncall.refresh();
			}
		});
	};

	const takeBack = (rota: Rota, override: RotaOverride) =>
		confirm({
			title: `Take back ${names.user(override.userId)}'s cover on ${rota.name}?`,
			body: 'Whoever has the turn anyway is on call again for that time.',
			action: 'Take back cover',
			run: async () => {
				await call(api.DELETE('/api/v1/rota-overrides/{id}', { params: { path: { id: override.id } } }));
				toast.ok('Cover taken back.');
				await oncall.refresh();
			}
		});

	const span = (o: RotaOverride, zone: string) => {
		const [from, to] = [Date.parse(o.startsAt), Date.parse(o.endsAt)];
		return `${dayIn(from, zone)}, ${timeIn(from, zone)} to ${dayIn(to, zone)}, ${timeIn(to, zone)}`;
	};
	const planned = (data: OnCall, rota: Rota) =>
		data.overrides.filter((o) => o.rotaId === rota.id && Date.parse(o.endsAt) > slowClock.now);
	const changes = (rota: Rota) => {
		const start = Date.parse(rota.startsAt);
		const weekly = rota.shiftDays % 7 === 0 ? ` on ${weekdayIn(start, rota.timezone)}` : '';
		return `Changes ${shiftLength(rota.shiftDays)}${weekly} at ${timeIn(start, rota.timezone)}, ${zoneName(rota.timezone)} time`;
	};
</script>

<PageTitle title="Rotas · On call" />
<Loadable from={oncall}>
	{#snippet children(data)}
		{#if data.rotas.length}
			<div class="space-y-10">
				{#each data.rotas as rota (rota.id)}
					{const on = $derived(turnAt(rota, data.overrides, slowClock.now))}
					<div id={rota.slug} class="scroll-mt-24">
						<Section title={rota.name} help={changes(rota)}>
							{#snippet actions()}
								{#if rota.managed}<Managed />{/if}
								{#if on}
									<Button
										needs="responder"
										blocked={rota.managed && 'This rota comes from your config files, so cover does too'}
										onclick={() => cover(rota, on)}
									>
										Arrange cover
									</Button>
								{/if}
								{#if session.can('admin') && !rota.managed}
									<Menu
										label="More for {rota.name}"
										items={[
											{ label: 'Edit', icon: Pencil, run: () => edit(rota) },
											{ label: 'Delete', icon: Trash2, danger: true, run: () => remove(rota, data) }
										]}
									/>
								{/if}
							{/snippet}
							<p class="mb-4">
								{#if on?.userId}
									<strong>{names.user(on.userId)}</strong> is on call until {momentIn(on.to, rota.timezone, slowClock.now)}.
									{#if on.insteadOf && on.insteadOf !== on.userId}They cover for {names.user(on.insteadOf)}.{/if}
								{:else}Nobody is on call.{/if}
							</p>
							<RotaPlanner
								{rota}
								overrides={data.overrides}
								onpick={session.can('responder') && !rota.managed ? (turn) => cover(rota, turn) : undefined}
							/>
							{#if session.can('responder') && !rota.managed}
								<p class="mt-2 text-sm text-ink-2">Choose a turn to arrange cover for it. Striped turns are cover.</p>
							{/if}
							{#if planned(data, rota).length}
								<h3 class="mt-6 text-lg">Cover</h3>
								<ul class="mt-1 divide-y divide-line border-y border-line">
									{#each planned(data, rota) as override (override.id)}
										<li class="flex flex-wrap items-center justify-between gap-x-6 gap-y-1 py-2">
											<p><strong>{names.user(override.userId)}</strong>, {span(override, rota.timezone)}</p>
											{#if !rota.managed}
												<Button size="small" needs="responder" onclick={() => takeBack(rota, override)}>Take back</Button>
											{/if}
										</li>
									{/each}
								</ul>
							{/if}
						</Section>
					</div>
				{/each}
			</div>
			{#if session.can('admin')}<div class="mt-10">
					<Button icon={Plus} onclick={() => edit(undefined)}>Add a rota</Button>
				</div>{/if}
		{:else}
			<Empty title="No rotas yet">
				A rota shares paging between people, a week at a time or however long you like. Without one, escalation policies page
				people by name.
				{#snippet actions()}
					{#if session.can('admin')}<Button look="primary" icon={Plus} onclick={() => edit(undefined)}>Add a rota</Button>{/if}
				{/snippet}
			</Empty>
		{/if}
		<RotaDialog bind:open={dialog} rota={editing} overrides={data.overrides} onsaved={() => oncall.refresh()} />
		{#if covering}<CoverDialog
				bind:open={covers}
				rota={covering.rota}
				turn={covering.turn}
				onsaved={() => oncall.refresh()}
			/>{/if}
	{/snippet}
</Loadable>
