<!--
  Starts planned work early. Alerts stay quiet until it ends, so when that is gets asked rather than
  assumed: the planned end may be days away.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { Maintenance } from '#lib/api/index.ts';
	import { slowClock } from '#lib/clock.svelte.ts';
	import { lengthOf } from '#lib/config/monitors.ts';
	import { atTime, endIfStartedNow } from '#lib/config/schedule.ts';
	import { Choice, Dialog, Field, Form, form } from '#lib/ui/index.ts';
	import { startNow } from '../actions.ts';

	interface Props {
		window: Maintenance;
		ondone: () => Promise<unknown>;
		onclose: () => void;
	}
	let { window, ondone, onclose }: Props = $props();

	// As they were when the dialog opened: once it has started, the window's own times are the new ones.
	const planned = untrack(() => ({
		startsAt: window.startsAt,
		endsAt: window.endsAt,
		length: Date.parse(window.endsAt) - Date.parse(window.startsAt)
	}));
	const it = untrack(() =>
		form({ until: 'length' as 'length' | 'planned' }, async ({ until }) => {
			await startNow(window, until === 'planned' ? planned.endsAt : undefined);
			await ondone();
		})
	);
</script>

<Dialog
	open
	title="Start {window.title} now?"
	description="Alerts about what it affects open no incidents until it ends.{window.public
		? ' Visitors see that it has started.'
		: ''}"
	{onclose}
>
	<Form of={it} submit="Start it" ondone={onclose} oncancel={onclose}>
		<Field name="until" label="When does it end?" group>
			<Choice
				bind:value={it.values.until}
				options={[
					{
						value: 'length',
						label: `After ${lengthOf(planned.length / 1000)}, as long as planned`,
						help: `It ends ${atTime(endIfStartedNow(planned, slowClock.now))}.`
					},
					{ value: 'planned', label: 'When it was going to end', help: `It ends ${atTime(planned.endsAt)}.` }
				]}
			/>
		</Field>
	</Form>
</Dialog>
