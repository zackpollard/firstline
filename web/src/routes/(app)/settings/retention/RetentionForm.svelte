<script lang="ts">
	import { untrack } from 'svelte';
	import type { RetentionSettings } from '#lib/api/index.ts';
	import { cantSave, saveOnceAgreed } from '#lib/people/settings.ts';
	import { Field, Form, form, Input, invalid, Section, toast } from '#lib/ui/index.ts';

	let { settings }: { settings: RetentionSettings } = $props();

	const keep = form<{ alertDays: number | null; outputDays: number | null }>(
		untrack(() => settings),
		async (_, next) => {
			let shorter: ('alertDays' | 'outputDays')[] = [];
			const saved = await saveOnceAgreed('retention', next, (now) => {
				shorter = (['alertDays', 'outputDays'] as const).filter((name) => next[name] && next[name] < now[name]);
				if (!shorter.length) return undefined;
				return {
					title: 'Keep details for a shorter time?',
					effects: shorter.map((name) =>
						name === 'alertDays'
							? `Alerts older than ${next.alertDays} days are deleted today.`
							: `Output of actions older than ${next.outputDays} days is cleared today.`
					),
					action: 'Delete the older ones',
					danger: true
				};
			});
			if (!saved) throw invalid(shorter[0]!, 'Not saved. Nothing was deleted.');
			toast.ok('Saved.');
		}
	);
	$effect(() => keep.follow(settings));
</script>

<Section
	title="Retention"
	help="How long the bulky details are kept. Incidents, their timelines, public updates and uptime are kept for good."
>
	<Form of={keep} look={keep.dirty ? 'primary' : 'plain'} submit="Save retention" blocked={cantSave('retention')}>
		<Field name="alertDays" label="Days to keep alerts" help="Every message a source sent, with all that was in it.">
			<Input type="number" min="1" bind:value={keep.values.alertDays} class="figures w-28!" />
		</Field>
		<Field
			name="outputDays"
			label="Days to keep what actions returned"
			help="Logs and other output the responder read. That the action happened, and who allowed it, is kept for good."
		>
			<Input type="number" min="1" bind:value={keep.values.outputDays} class="figures w-28!" />
		</Field>
	</Form>
</Section>
