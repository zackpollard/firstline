<!-- Puts someone else on call for part of a rota. -->
<script lang="ts">
	import { api, call, type Rota } from '#lib/api/index.ts';
	import { names, shared } from '#lib/data/index.ts';
	import { fromZonedInput, toZonedInput, zoneName } from '#lib/people/zoned.ts';
	import type { Turn } from '#lib/people/schedule.ts';
	import { Dialog, Field, Form, form, Input, invalid, Select, toast } from '#lib/ui/index.ts';

	interface Props {
		open: boolean;
		rota: Rota;
		/** The turn to fill the form with. */
		turn: Turn;
		onsaved: () => Promise<unknown>;
	}
	let { open = $bindable(), rota, turn, onsaved }: Props = $props();

	const cover = form({ userId: '', startsAt: '', endsAt: '' }, async ({ userId, startsAt, endsAt }) => {
		if (!userId) throw invalid('userId', 'Choose who covers.');
		const [from, to] = [fromZonedInput(startsAt, rota.timezone), fromZonedInput(endsAt, rota.timezone)];
		if (!from) throw invalid('startsAt', 'Enter a date and time.');
		if (!to) throw invalid('endsAt', 'Enter a date and time.');
		const body = { userId, startsAt: from, endsAt: to };
		await call(api.POST('/api/v1/rotas/{id}/overrides', { params: { path: { id: rota.id } }, body }));
		await onsaved();
		toast.ok(`${names.user(userId)} covers ${rota.name}.`);
	});

	$effect(() => {
		if (!open) return;
		const zone = rota.timezone;
		cover.reset({
			userId: '',
			startsAt: toZonedInput(Math.max(turn.from, Date.now()), zone),
			endsAt: toZonedInput(turn.to, zone)
		});
	});

	const people = $derived([
		{ value: '', label: 'Choose a person' },
		...(shared.users.data ?? []).filter((u) => !u.disabled && u.id !== turn.userId).map((u) => ({ value: u.id, label: u.name }))
	]);
</script>

<Dialog
	bind:open
	title="Arrange cover on {rota.name}"
	description="{turn.userId
		? `${names.user(turn.userId)} is on call then.`
		: 'Nobody is on call then.'} Shorten the times to cover only part of it."
>
	<Form of={cover} submit="Arrange cover" ondone={() => (open = false)} oncancel={() => (open = false)}>
		<Field name="userId" label="Who covers"><Select bind:value={cover.values.userId} options={people} /></Field>
		<div class="grid grid-cols-1 gap-5 sm:grid-cols-2">
			<Field name="startsAt" label="From"><Input type="datetime-local" bind:value={cover.values.startsAt} /></Field>
			<Field name="endsAt" label="Until"><Input type="datetime-local" bind:value={cover.values.endsAt} /></Field>
		</div>
		<p class="-mt-2 text-sm text-ink-2">Times are in {zoneName(rota.timezone)}.</p>
	</Form>
</Dialog>
