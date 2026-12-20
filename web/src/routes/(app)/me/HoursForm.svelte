<!-- When someone's pages may arrive, in their own time zone. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { refreshAll } from '$app/navigation';
	import { api, call, type User } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { shared } from '#lib/data/index.ts';
	import { hoursAt, minutesOf } from '#lib/people/hours.ts';
	import HoursEditor from '#lib/people/HoursEditor.svelte';
	import { momentIn, timeIn } from '#lib/people/zoned.ts';
	import { Field, Form, form, Glyph, invalid, TimezoneSelect, toast } from '#lib/ui/index.ts';

	let { user }: { user: User } = $props();

	const hours = form(
		untrack(() => ({ timezone: user.timezone, hours: $state.snapshot(user.hours) })),
		async (values) => {
			const wrong = values.hours.find(
				(w) => !w.days.length || minutesOf(w.start) === undefined || minutesOf(w.end) === undefined
			);
			if (wrong)
				throw invalid(
					'hours',
					wrong.days.length ? 'Enter when each stretch starts and ends.' : 'Choose at least one day for each stretch.'
				);
			await call(api.PATCH('/api/v1/me', { body: values }));
			await Promise.all([refreshAll(), shared.users.refresh()]);
			toast.ok('Your hours are saved.');
		}
	);
	const now = $derived(slowClock.now);
	const reach = $derived(hoursAt(hours.values.hours, hours.values.timezone, now));
</script>

<Form of={hours} look={hours.dirty ? 'primary' : 'plain'} submit="Save hours">
	<Field name="hours" label="Pages may reach you" group><HoursEditor bind:value={hours.values.hours} /></Field>
	<Field name="timezone" label="Your time zone" help="It's {timeIn(now, hours.values.timezone)} there now.">
		<TimezoneSelect bind:value={hours.values.timezone} />
	</Field>
	<p class="flex items-start gap-2 border-t border-line pt-4" role="status">
		{#if reach.open}
			<Glyph shape="ok" class="mt-[0.3em] text-ok" />
			With these hours a page would reach you now{reach.changes
				? `, until ${momentIn(reach.changes, hours.values.timezone, now)}`
				: ''}.
		{:else}
			<Glyph shape="hold" class="mt-[0.3em] text-idle" />
			With these hours a page that can wait passes you by now{reach.changes
				? `, until ${momentIn(reach.changes, hours.values.timezone, now)}`
				: ''}.
		{/if}
	</p>
</Form>
