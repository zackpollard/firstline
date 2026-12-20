<!-- The life of an incident as four waits, in the order they happen. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { CorrelationSettings } from '#lib/api/index.ts';
	import { cantSave, saveSettings, withSpokenLimits } from '#lib/people/settings.ts';
	import { Choice, DurationInput, Field, Form, form, Section, toast } from '#lib/ui/index.ts';

	let { settings }: { settings: CorrelationSettings } = $props();

	type Values = {
		[K in keyof CorrelationSettings]: CorrelationSettings[K] extends number ? number | null : CorrelationSettings[K];
	};
	const timing = form<Values>(
		untrack(() => settings),
		async (_, changed) => {
			await withSpokenLimits(1, () => saveSettings('correlation', changed));
			toast.ok('Saved. It applies to alerts from now on.');
		}
	);
	$effect(() => timing.follow(settings));
	const steps = [
		{
			name: 'graceSeconds' as const,
			title: 'Something fails',
			label: 'Wait before it counts',
			help: 'Long enough that a restart or a hiccup opens nothing. A single check can have its own wait.'
		},
		{
			name: 'groupSeconds' as const,
			title: 'An incident opens',
			label: 'More failures join it for',
			help: 'When they share a host or depend on each other, so one broken disk is one incident.'
		},
		{
			name: 'resolveSeconds' as const,
			title: 'Everything works again',
			label: 'Watch it before closing',
			help: 'Then it resolves by itself, unless a person has taken it, a question is still open, or someone set an impact by hand.'
		},
		{
			name: 'reopenSeconds' as const,
			title: 'It comes back',
			label: 'Open the same incident again within',
			help: 'After that, a failure is a new incident.'
		}
	];
</script>

<Section title="Detection" help="When failing checks become an incident, and when that ends.">
	<Form of={timing} look={timing.dirty ? 'primary' : 'plain'} submit="Save detection" blocked={cantSave('correlation')}>
		<ol>
			{#each steps as step (step.name)}
				<li class="relative ml-1.5 border-l-2 border-line-strong pb-7 pl-7 last:pb-2">
					<span class="absolute top-1.5 -left-[0.4375rem] size-3 rounded-full bg-ink"></span>
					<p class="sign mb-3 text-lg">{step.title}</p>
					<Field name={step.name} label={step.label} help={step.help}>
						<DurationInput bind:value={timing.values[step.name]} />
					</Field>
				</li>
			{/each}
		</ol>
		<Field name="unmapped" label="When a check that belongs to no component fails" group>
			<Choice
				bind:value={timing.values.unmapped}
				options={[
					{
						value: 'incident',
						label: 'Open an incident',
						help: "It's internal, so the public page doesn't change. Nothing gets missed."
					},
					{ value: 'ignore', label: 'Do nothing', help: 'It still shows up under Signals, for someone to sort.' }
				]}
			/>
		</Field>
	</Form>
</Section>
