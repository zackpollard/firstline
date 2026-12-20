<!--
  One rule: which checks, and what about them. The checks it would take are listed while typing. It
  only changes the list on the page; saving the list is a step of its own.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { Check, Source } from '#lib/api/index.ts';
	import { badPattern, previewRules, ruleMatches, type RuleValues } from '#lib/config/rules.ts';
	import { shared } from '#lib/data/index.ts';
	import { plural, spokenDuration, visible } from '#lib/format.ts';
	import {
		Checkbox,
		DurationInput,
		Field,
		Form,
		form,
		Input,
		invalid,
		PairsInput,
		Picker,
		Select,
		Status
	} from '#lib/ui/index.ts';

	interface Props {
		rule: RuleValues;
		/** The whole list with this rule in its place, to show what it gets and what others get first. */
		others: (rule: RuleValues) => { rules: RuleValues[]; at: number };
		checks: readonly Check[];
		sources: readonly Source[];
		submit: string;
		ondone: (rule: RuleValues) => void;
		oncancel: () => void;
	}
	let { rule, others, checks, sources, submit, ondone, oncancel }: Props = $props();

	const it = untrack(() =>
		form(rule, async (values) => {
			const bad = badPattern(values);
			if (bad) throw invalid(bad.field, `Firstline can't read the pattern ${bad.pattern}. A [ needs a ] after it.`);
			ondone(values);
		})
	);
	const SHOWN = 12;
	const values = $derived($state.snapshot(it.values));
	const everything = $derived(!values.sourceId && !values.matchName && !Object.keys(values.matchLabels).length);
	const found = $derived(checks.filter((c) => ruleMatches(values, c)));
	const preview = $derived.by(() => {
		const { rules, at } = others(values);
		return previewRules(rules, checks).rules[at]!;
	});
	const labelNames = $derived([...new Set(checks.flatMap((c) => Object.keys(c.labels)))].sort());
	const usualGrace = $derived(shared.settings.data?.correlation.graceSeconds);
</script>

<Form of={it} {submit} {oncancel}>
	<fieldset class="flex flex-col gap-5 border-t border-line pt-4">
		<legend class="sign pr-3 text-lg">Which checks?</legend>
		<Field name="sourceId" label="From">
			<Select
				bind:value={it.values.sourceId}
				options={[{ value: null, label: 'Any source' }, ...sources.map((s) => ({ value: s.id, label: s.name }))]}
			/>
		</Field>
		<Field
			name="matchName"
			label="Named"
			optional
			help="Use * for anything: photos* matches every name that starts with photos. Upper or lower case doesn't matter."
		>
			<Input mono bind:value={it.values.matchName} placeholder="Any name" />
		</Field>
		<Field name="matchLabels" label="With these labels" group optional>
			{#snippet help()}
				{#if labelNames.length}Your checks have {labelNames.slice(0, 8).join(', ')}{labelNames.length > 8 ? ' and others' : ''}. *
					works here too.{:else}None of your checks has labels.{/if}
			{/snippet}
			<PairsInput bind:value={it.values.matchLabels} names={['Label', 'Pattern']} />
		</Field>

		<div role="status" class="border-l-4 border-line-strong bg-surface px-4 py-3">
			<p class="font-semibold">
				{#if everything}This matches every check{:else if found.length}This matches {plural(found.length, 'check')}{:else}This
					matches nothing yet{/if}
			</p>
			{#if found.length}
				<ul class="mt-1.5 space-y-0.5">
					{#each found.slice(0, SHOWN) as check (check.id)}
						{const beaten = $derived(preview.beaten.find((b) => b.check.id === check.id))}
						<li class="flex flex-wrap items-baseline gap-x-2">
							<Status group="checkState" value={check.state} look="glyph" class="relative top-[0.1em]" />
							<span class="min-w-0 break-words">{visible(check.name)}</span>
							{#if beaten}<span class="text-sm text-ink-2">rule {beaten.by + 1} gets it first</span>
							{:else if preview.fixed.includes(check)}<span class="text-sm text-ink-2">
									{check.managed ? 'set in your config files' : 'edited by hand'}, so it stays as it is
								</span>{/if}
						</li>
					{/each}
				</ul>
				{#if found.length > SHOWN}<p class="mt-1 text-sm text-ink-2">And {found.length - SHOWN} more.</p>{/if}
			{:else}<p class="text-ink-2">New checks that match it later are still placed by it.</p>{/if}
		</div>
	</fieldset>

	<fieldset class="flex flex-col gap-5 border-t border-line pt-4">
		<legend class="sign pr-3 text-lg">What about them?</legend>
		<Field name="componentId" label="They belong to" optional>
			<Picker
				bind:value={it.values.componentId}
				placeholder="No component"
				options={(shared.components.data ?? []).map((c) => ({ value: c.id, label: c.name, help: c.description }))}
			/>
		</Field>
		<Checkbox
			bind:checked={it.values.muted}
			label="Mute them"
			help="They're recorded, but never change a status or open an incident."
		/>
		{#if !it.values.muted}
			<Field name="impact" label="When one fires">
				<Select
					bind:value={it.values.impact}
					options={[
						{ value: null, label: 'Follow the source' },
						{ value: 'outage', label: "It's an outage" },
						{ value: 'degraded', label: "It's degraded" },
						{ value: 'none', label: 'It has no impact' }
					]}
				/>
			</Field>
			<Field
				name="graceSeconds"
				label="Wait before it counts"
				optional
				help={usualGrace === undefined ? undefined : `Empty means the usual ${spokenDuration(usualGrace)}.`}
			>
				<DurationInput bind:value={it.values.graceSeconds} />
			</Field>
		{/if}
	</fieldset>
</Form>
