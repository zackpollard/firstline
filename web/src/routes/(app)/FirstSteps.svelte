<!-- What a new install needs before it's any use, in place of an overview that has nothing to show yet. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Channel, Overview, Runner, Settings } from '#lib/api/index.ts';
	import { loadSources } from '#lib/config/load.ts';
	import { Button, Glyph, Section } from '#lib/ui/index.ts';
	import { firstSteps } from './overview.ts';

	interface Props {
		overview: Overview;
		settings: Settings | undefined;
		channels: readonly Channel[] | undefined;
		runners: readonly Runner[] | undefined;
	}
	let { overview, settings, channels, runners }: Props = $props();

	const sources = loadSources();
	const steps = $derived(firstSteps({ overview, settings, channels, runners, sources: sources.data }));
	const next = $derived(steps.find((step) => !step.done));
</script>

<Section title="Set it up" help="In any order, though this one works well. Each takes a few minutes.">
	<ol class="border-t border-line">
		{#each steps as step, i (step.to)}
			<li
				class="grid grid-cols-[2.25rem_minmax(0,1fr)] items-start gap-x-3 gap-y-3 border-b border-line py-5 md:grid-cols-[2.75rem_minmax(0,1fr)_auto]"
			>
				{#if step.done}<Glyph shape="ok" class="mt-0.5 size-6! text-ok" />
				{:else}<span class="sign figures text-3xl leading-none" aria-hidden="true">{i + 1}</span>{/if}
				<div class="min-w-0">
					<h3 class="text-lg">
						{step.title}{#if step.done}<span class="sr-only">, done</span>{/if}
					</h3>
					<p class="mt-1 max-w-prose text-ink-2">{step.why}</p>
				</div>
				<div class="max-md:col-start-2">
					<Button look={step === next ? 'primary' : 'plain'} href={resolve(step.to)}>{step.go}</Button>
				</div>
			</li>
		{/each}
	</ol>
</Section>
