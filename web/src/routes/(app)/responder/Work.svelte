<!-- What it works on, when it hands over, and what it should always keep in mind. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { EngineStatus, ResponderSettings } from '#lib/api/index.ts';
	import { cantSave, saveSettings } from '#lib/people/settings.ts';
	import { Checkbox, Field, Form, form, Input, Section, Select, Textarea, toast } from '#lib/ui/index.ts';
	import { options } from '#lib/words.ts';

	let { settings, engine }: { settings: ResponderSettings; engine: EngineStatus | undefined } = $props();

	const workOf = ({ model, minSeverity, web, maxConcurrent }: ResponderSettings) => ({
		...{ model, minSeverity, web, maxConcurrent: maxConcurrent as number | null }
	});
	const work = form(
		untrack(() => workOf(settings)),
		async (_, changed) => {
			await saveSettings('responder', changed);
			toast.ok('Saved. Incidents that open from now on use it.');
		}
	);
	const limitsOf = ({ maxMinutes, maxActions, maxCostUsd }: ResponderSettings) => ({
		...{ maxMinutes: maxMinutes as number | null, maxActions: maxActions as number | null },
		maxCostUsd: maxCostUsd as number | null
	});
	const limits = form(
		untrack(() => limitsOf(settings)),
		async (_, changed) => {
			await saveSettings('responder', { ...changed, ...(changed.maxCostUsd === null && { maxCostUsd: 0 }) });
			toast.ok('Limits saved.');
		}
	);
	const standing = form(
		untrack(() => ({ instructions: settings.instructions })),
		async (_, changed) => {
			await saveSettings('responder', changed);
			toast.ok('Saved. It reads them at the start of every incident.');
		}
	);
	$effect(() => {
		work.follow(workOf(settings));
		limits.follow(limitsOf(settings));
		standing.follow({ instructions: settings.instructions });
	});
	const blocked = $derived(cantSave('responder'));

	const models = $derived(
		[...new Set([...(engine?.models ?? []), work.values.model])].map((model) => ({
			value: model,
			label: /^[a-z]+$/.test(model) ? model.charAt(0).toUpperCase() + model.slice(1) : model
		}))
	);
	const severities = options('severity').map((o) => ({
		...o,
		label: { minor: 'Every incident', major: 'Major and critical ones', critical: 'Critical ones only' }[o.value]
	}));
	const handover = $derived.by(() => {
		const { maxMinutes, maxActions, maxCostUsd } = limits.values;
		const parts = [`${maxMinutes ?? 0} minutes of work`, `${maxActions ?? 0} actions`, ...(maxCostUsd ? [`$${maxCostUsd}`] : [])];
		return `${parts.slice(0, -1).join(', ')} or ${parts.at(-1)}`;
	});
</script>

<div class="grid grid-cols-1 gap-x-12 gap-y-10 lg:grid-cols-2">
	<Section title="What it works on">
		<Form of={work} look={work.dirty ? 'primary' : 'plain'} submit="Save" {blocked}>
			<Field name="model" label="Model" help="A larger model thinks harder and costs more.">
				<Select bind:value={work.values.model} options={models} />
			</Field>
			<Field name="minSeverity" label="Starts by itself on" help="You can put it on any other incident by hand.">
				<Select bind:value={work.values.minSeverity} options={severities} />
			</Field>
			<Field name="maxConcurrent" label="Incidents at the same time" help="More than this wait their turn.">
				<Input type="number" min="1" max="20" bind:value={work.values.maxConcurrent} class="figures w-24!" />
			</Field>
			<Checkbox
				bind:checked={work.values.web}
				label="Read public pages and search the web"
				help="Sites see the addresses it visits. The engine sees search terms. Searches count towards the cost limit."
			/>
		</Form>
	</Section>

	<Section title="Limits" help="On one incident it stops and pages a person after {handover}, whichever comes first.">
		<Form of={limits} look={limits.dirty ? 'primary' : 'plain'} submit="Save limits" {blocked}>
			<Field name="maxMinutes" label="Minutes of work" help="Time spent waiting for a person doesn't count.">
				<Input type="number" min="1" bind:value={limits.values.maxMinutes} class="figures w-24!" />
			</Field>
			<Field name="maxActions" label="Actions" help="Restarts and changes. Looking at things doesn't count.">
				<Input type="number" min="0" bind:value={limits.values.maxActions} class="figures w-24!" />
			</Field>
			<Field name="maxCostUsd" label="Cost in US dollars" help="0 means no limit.">
				<Input type="number" min="0" step="0.5" bind:value={limits.values.maxCostUsd} class="figures w-24!" />
			</Field>
		</Form>
	</Section>

	<Section
		title="Standing instructions"
		help="What you'd tell a colleague on their first day: what matters, what can wait, what to leave alone. For one service, write a runbook instead."
		class="lg:col-span-2"
	>
		<Form of={standing} look={standing.dirty ? 'primary' : 'plain'} submit="Save instructions" {blocked}>
			<Field name="instructions" label="Instructions" optional>
				<Textarea rows={5} bind:value={standing.values.instructions} />
			</Field>
		</Form>
	</Section>
</div>
