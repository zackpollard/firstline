<!-- Plans maintenance, or changes it. Once it's under way the server only takes a new end, title and description. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type Maintenance } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { lengthOf } from '#lib/config/monitors.ts';
	import PrivateWarning from '#lib/parts/PrivateWarning.svelte';
	import { alongside, atTime, clashes, roughly, usualStart } from '#lib/config/schedule.ts';
	import { shared } from '#lib/data/index.ts';
	import { fromLocalInput, listed, toLocalInput } from '#lib/format.ts';
	import { Button, Checkbox, Field, Form, form, Input, localTimezone, Notice, Picker, Textarea, toast } from '#lib/ui/index.ts';

	interface Props {
		/** The one to change. */
		window?: Maintenance | undefined;
		/** One to plan again, at another time. */
		like?: Maintenance | undefined;
		/** The day to start on, for a new one. */
		day?: Date | undefined;
		/** Everything planned, to point out what overlaps. */
		others: readonly Maintenance[];
		ondone: (saved: Maintenance) => void;
		oncancel: () => void;
	}
	let { window: existing, like, day, others, ondone, oncancel }: Props = $props();

	const HOUR = 3_600_000;
	const from = untrack(() => existing ?? like);
	const start = untrack(() => {
		const length = from ? Date.parse(from.endsAt) - Date.parse(from.startsAt) : HOUR;
		const startsAt = existing ? new Date(existing.startsAt) : usualStart(day ?? new Date(), Date.now());
		return {
			title: from?.title ?? '',
			description: from?.description ?? '',
			public: from?.public ?? true,
			componentIds: from?.componentIds ?? [],
			startsAt: toLocalInput(startsAt),
			endsAt: toLocalInput(existing?.endsAt ?? new Date(startsAt.getTime() + length))
		};
	});
	const active = $derived(existing?.status === 'active');

	// The inputs only hold minutes. A time nobody touched is sent back exactly as it was, because the
	// server takes any other start of something that's under way for a change.
	const exact = (input: string, was: string, stored: string | undefined) =>
		input === was && stored ? stored : fromLocalInput(input);

	let saved: Maintenance | undefined;
	const it = form(start, async ({ startsAt, endsAt, ...values }) => {
		const body = {
			...values,
			startsAt: exact(startsAt, start.startsAt, existing?.startsAt)!,
			endsAt: exact(endsAt, start.endsAt, existing?.endsAt)!
		};
		saved = existing
			? await call(api.PUT('/api/v1/maintenance/{id}', { params: { path: { id: existing.id } }, body }))
			: await call(api.POST('/api/v1/maintenance', { body }));
		toast.ok(
			saved.status === 'active' && !active
				? `${saved.title} has started.`
				: existing
					? `${saved.title} saved.`
					: `${saved.title} is planned.`
		);
		await Promise.all([shared.overview.refresh(), shared.components.refresh()]);
	});
	const values = $derived(it.values);

	const startsAt = $derived(fromLocalInput(values.startsAt));
	const endsAt = $derived(fromLocalInput(values.endsAt));
	const length = $derived(startsAt && endsAt ? Date.parse(endsAt) - Date.parse(startsAt) : 0);
	const past = $derived(!!startsAt && Date.parse(startsAt) <= slowClock.now);

	const components = $derived(shared.components.data ?? []);
	const dragged = $derived(alongside(components, values.componentIds));
	// A pinned status wins over maintenance, though the alerts are quiet all the same.
	const pinned = $derived(
		[...components.filter((c) => values.componentIds.includes(c.id)), ...dragged].filter((c) => c.overrideStatus)
	);
	const overlapping = $derived(clashes({ id: existing?.id, startsAt, endsAt, componentIds: values.componentIds }, others));

	/** Keeps the length when the start moves, which is what people mean by moving something. */
	function moveStart(next: string) {
		const ends = fromLocalInput(next);
		if (ends && length > 0) it.values.endsAt = toLocalInput(new Date(Date.parse(ends) + length));
		it.values.startsAt = next;
	}
	const setLength = (ms: number) => {
		if (startsAt) it.values.endsAt = toLocalInput(new Date(Date.parse(startsAt) + ms));
	};
</script>

<Form
	of={it}
	submit={existing ? 'Save changes' : past ? 'Start maintenance' : 'Plan maintenance'}
	ondone={() => saved && ondone(saved)}
	{oncancel}
>
	{#if active}
		<Notice>
			It's under way, so only its end, title and description can change. To change anything else, finish it and plan another.
		</Notice>
	{/if}
	<Field name="title" label="What's happening?" help={values.public ? 'This is the heading visitors see.' : undefined}>
		<Input bind:value={it.values.title} />
	</Field>

	{#if !active}
		<Field
			name="componentIds"
			label="What it affects"
			help="While it runs, their alerts open no incidents and the time doesn't count as downtime."
		>
			<Picker
				multiple
				bind:value={it.values.componentIds}
				options={components.map((c) => ({ value: c.id, label: c.name, help: c.description }))}
			/>
		</Field>
		{#if dragged.length}
			<p class="-mt-2 border-l-4 border-work bg-surface px-4 py-3" role="status">
				{listed(
					dragged.map((c) => c.name),
					6
				)}
				{dragged.length === 1 ? 'goes' : 'go'} into maintenance too, because {dragged.length === 1 ? 'it needs' : 'they need'} what
				you chose.
			</p>
		{/if}
		{#if pinned.length}
			<p class="-mt-2 text-sm text-ink-2">
				{listed(pinned.map((c) => c.name))}
				{pinned.length === 1 ? 'keeps the status that was' : 'keep the statuses that were'} pinned by hand, but
				{pinned.length === 1 ? 'its' : 'their'} alerts are quiet too.
			</p>
		{/if}
		<Field name="startsAt" label="Starts">
			<Input type="datetime-local" bind:value={() => it.values.startsAt, (next) => moveStart(String(next ?? ''))} />
		</Field>
	{/if}
	<Field name="endsAt" label="Ends">
		{#snippet help()}
			Times are in your time zone, {localTimezone.replaceAll('_', ' ')}.
		{/snippet}
		<Input type="datetime-local" bind:value={it.values.endsAt} />
		{#if !active}
			<div class="mt-2 flex flex-wrap gap-1.5" role="group" aria-label="Length">
				{#each [0.5, 1, 2, 4, 8] as hours (hours)}
					<Button
						size="small"
						aria-pressed={length === hours * HOUR}
						class="aria-pressed:border-ink aria-pressed:bg-hover"
						onclick={() => setLength(hours * HOUR)}
					>
						{roughly(hours * HOUR)}
					</Button>
				{/each}
			</div>
		{/if}
	</Field>
	{#if startsAt && endsAt && length > 0}
		<p class="border-l-4 border-line-strong bg-surface px-4 py-3" role="status">
			{#if active}It ends by itself {atTime(endsAt)}.
			{:else if past}It starts as soon as you save it, and ends by itself {atTime(endsAt)}.
			{:else}It starts by itself {atTime(startsAt)} and ends by itself {lengthOf(length / 1000)} later.{/if}
		</p>
	{/if}
	{#if overlapping.length}
		<Notice tone="warn">
			{listed(overlapping.map((m) => m.title))}
			{overlapping.length === 1 ? 'affects' : 'affect'} some of the same components at that time.
		</Notice>
	{/if}

	{#if !active}
		<Checkbox
			bind:checked={it.values.public}
			label="Announce it on the status page"
			help="Visitors see what's planned, when, and which public components it affects."
		/>
	{/if}
	<Field
		name="description"
		label="Details"
		optional
		help={values.public
			? 'What visitors will notice, and what keeps working. Markdown works.'
			: 'For the people who can sign in. Markdown works.'}
	>
		<Textarea rows={4} bind:value={it.values.description} />
	</Field>
	{#if values.public}<PrivateWarning text={`${values.title}\n${values.description}`} />{/if}
</Form>
