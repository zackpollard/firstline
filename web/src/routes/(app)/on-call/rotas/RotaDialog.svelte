<!-- Adds a rota or changes one, with the next turns shown as they'd come out. -->
<script lang="ts">
	import { api, call, type Rota, type RotaOverride } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { names } from '#lib/data/index.ts';
	import { slugify } from '#lib/format.ts';
	import PeopleOrder from '#lib/people/PeopleOrder.svelte';
	import { turns } from '#lib/people/schedule.ts';
	import { DAY, dayIn, fromZonedInput, timeIn, toZonedInput } from '#lib/people/zoned.ts';
	import { Dialog, Field, Form, form, Input, invalid, localTimezone, TimezoneSelect, toast } from '#lib/ui/index.ts';

	interface Props {
		open: boolean;
		rota?: Rota | undefined;
		overrides: readonly RotaOverride[];
		onsaved: () => Promise<unknown>;
	}
	let { open = $bindable(), rota, overrides, onsaved }: Props = $props();

	const blank = () => {
		const monday = new Date();
		monday.setDate(monday.getDate() - ((monday.getDay() + 6) % 7));
		monday.setHours(9, 0, 0, 0);
		const startsAt = toZonedInput(monday.getTime(), localTimezone);
		return { name: '', slug: '', members: [] as string[], shiftDays: 7 as number | null, startsAt, timezone: localTimezone };
	};
	let named = $state(false);

	const draft = form(blank(), async ({ startsAt, shiftDays, ...values }) => {
		const starts = fromZonedInput(startsAt, values.timezone);
		if (!starts) throw invalid('startsAt', 'Enter a date and time.');
		const body = { ...values, startsAt: starts, shiftDays: shiftDays as number };
		if (rota) await call(api.PUT('/api/v1/rotas/{id}', { params: { path: { id: rota.id } }, body }));
		else await call(api.POST('/api/v1/rotas', { body }));
		await onsaved();
		toast.ok(`${values.name} ${rota ? 'saved' : 'added'}.`);
	});

	$effect(() => {
		if (!open) return;
		named = !!rota;
		if (!rota) return draft.reset(blank());
		const { name, slug, members, shiftDays, startsAt, timezone } = rota;
		draft.reset({ name, slug, members, shiftDays, startsAt: toZonedInput(startsAt, timezone), timezone });
	});

	const preview = $derived.by(() => {
		const { members, shiftDays, startsAt, timezone } = draft.values;
		const starts = fromZonedInput(startsAt, timezone);
		if (!members.length || !shiftDays || shiftDays < 1 || shiftDays > 90 || !Number.isInteger(shiftDays) || !starts) return [];
		const from = Math.max(slowClock.now, Date.parse(starts));
		const plan = { id: rota?.id ?? '', timezone, startsAt: starts, shiftDays, members: $state.snapshot(members) };
		return turns(plan, overrides, from, from + (members.length + 1) * shiftDays * DAY).slice(0, 5);
	});
</script>

<Dialog
	bind:open
	title={rota ? `Edit ${rota.name}` : 'Add a rota'}
	description="People take turns being on call. An escalation policy decides when the one on call is paged."
>
	<Form of={draft} submit={rota ? 'Save rota' : 'Add rota'} ondone={() => (open = false)} oncancel={() => (open = false)}>
		<Field name="name" label="Name">
			<Input
				bind:value={
					() => draft.values.name,
					(name) => {
						draft.values.name = String(name ?? '');
						if (!named) draft.values.slug = slugify(draft.values.name);
					}
				}
			/>
		</Field>
		<Field name="members" label="People" group help="In the order they take turns.">
			<PeopleOrder bind:value={draft.values.members} />
		</Field>
		<div class="grid grid-cols-1 gap-5 sm:grid-cols-[8rem_1fr]">
			<Field name="shiftDays" label="Days each">
				<Input type="number" min="1" max="90" bind:value={draft.values.shiftDays} />
			</Field>
			<Field name="startsAt" label="First turn starts" help="Later turns change at the same time of day.">
				<Input type="datetime-local" bind:value={draft.values.startsAt} />
			</Field>
		</div>
		<Field name="timezone" label="Time zone"><TimezoneSelect bind:value={draft.values.timezone} /></Field>
		<Field name="slug" label="Short name" help="Config files refer to the rota by this.">
			<Input
				mono
				bind:value={
					() => draft.values.slug,
					(slug) => {
						draft.values.slug = String(slug ?? '');
						named = true;
					}
				}
			/>
		</Field>
		{#if preview.length}
			<div class="border-t border-line pt-4">
				<p class="font-semibold">With these, the turns are</p>
				<ol class="mt-1.5 space-y-1">
					{#each preview as turn (turn.from)}
						<li class="flex gap-4">
							<span class="figures w-36 shrink-0 text-ink-2">
								{dayIn(turn.from, draft.values.timezone)}, {timeIn(turn.from, draft.values.timezone)}
							</span>
							<span>{turn.userId ? names.user(turn.userId) : 'Nobody'}{turn.cover ? ' (cover)' : ''}</span>
						</li>
					{/each}
				</ol>
			</div>
		{/if}
	</Form>
</Dialog>
