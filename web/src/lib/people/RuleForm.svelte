<!-- The form for one rule, which spells the rule out in words as it's put together. -->
<script lang="ts">
	import { untrack, type Snippet } from 'svelte';
	import type { ToolSpec } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { plural } from '#lib/format.ts';
	import {
		Checkbox,
		Choice,
		Field,
		Form,
		form,
		Input,
		Notice,
		PairsInput,
		Picker,
		Select,
		TagInput,
		Textarea
	} from '#lib/ui/index.ts';
	import { options } from '#lib/words.ts';
	import { aboutTool, blankRule, limitHelp, mayAllow, stillAsks, toDraft, type RuleDraft, type ToolClass } from './rules.ts';
	import RuleText from './RuleText.svelte';

	interface Props {
		/** The rule to change, or to start a new one from when it has no ID. */
		rule: RuleDraft | undefined;
		tools: readonly ToolSpec[];
		/** Also closes the form once it worked. */
		save: (rule: RuleDraft) => Promise<unknown>;
		/** What the button does, when it isn't saving a rule or adding one. */
		submit?: string;
		oncancel: () => void;
		/** What to read before pressing that button, below the fields. */
		children?: Snippet;
	}
	let { rule, tools, save, submit, oncancel, children }: Props = $props();

	const draft = form<RuleDraft>(
		untrack(() => toDraft(rule ?? blankRule)),
		(values) => save({ ...values, maxPerIncident: mayAllow(values) ? values.maxPerIncident || null : null })
	);

	const kinds: { value: ToolClass; label: string; help: string }[] = options('toolClass');
	const now = $derived(
		draft.values.tools.length || draft.values.classes.length ? tools.filter((t) => aboutTool(draft.values, t)) : tools
	);
	const asks = $derived(stillAsks(draft.values, tools));
	const slugs = $derived((shared.components.data ?? []).map((c) => ({ value: c.slug, label: c.name })));
	const autonomous = [
		{ value: null, label: 'The same' },
		{ value: 'allow' as const, label: "Doesn't ask" },
		{ value: 'ask' as const, label: 'Asks first' },
		{ value: 'deny' as const, label: 'Not allowed' }
	];
	const effects = [
		{ value: 'allow' as const, label: 'Let it', help: 'It runs straight away. In observe mode it still asks.' },
		{ value: 'ask' as const, label: 'Ask first', help: 'Someone has to approve each one.' },
		{ value: 'deny' as const, label: 'Never', help: "It can't run, and nobody can approve it from here." }
	];
</script>

<Form of={draft} submit={submit ?? (rule?.id ? 'Save rule' : 'Add rule')} {oncancel}>
	<div class="sticky -top-5 z-10 -mx-5 -mt-5 border-b border-line bg-surface px-5 py-3.5 md:-mx-6 md:px-6" aria-live="polite">
		<p class="text-lg/snug"><RuleText rule={draft.values} /></p>
		<p class="mt-1 text-sm text-ink-2">
			{#if now.length === tools.length}Covers every tool it has now.
			{:else if now.length}Covers {plural(now.length, 'tool')} it has now: {now
					.slice(0, 5)
					.map((t) => t.name)
					.join(', ')}{now.length > 5 ? ' and others' : ''}.
			{:else}None of the tools it has now match this.{/if}
		</p>
	</div>

	<Field name="effect" label="What happens" group><Choice bind:value={draft.values.effect} options={effects} /></Field>

	<fieldset class="grid grid-cols-1 gap-x-8 gap-y-5 border-t border-line pt-4 md:grid-cols-2">
		<legend class="sign pr-3 text-lg">To which actions</legend>
		<Field name="classes" label="Kinds of action" group help="None chosen means any kind.">
			<div class="space-y-2">
				{#each kinds as kind (kind.value)}
					<Checkbox
						label={kind.label}
						help={kind.help}
						bind:checked={
							() => draft.values.classes.includes(kind.value),
							(on) =>
								(draft.values.classes = on
									? [...draft.values.classes, kind.value]
									: draft.values.classes.filter((c) => c !== kind.value))
						}
					/>
				{/each}
			</div>
		</Field>
		<div class="space-y-5">
			<Field
				name="tools"
				label="Tools"
				optional
				help="Names or patterns such as docker_*. Press Enter after each. Empty means any."
			>
				<TagInput bind:value={draft.values.tools} />
			</Field>
			<Field name="runners" label="Hosts" optional help="Names or patterns such as web-*. Empty means any.">
				<TagInput bind:value={draft.values.runners} />
			</Field>
			<Field name="components" label="Only while one of these is affected" optional>
				<Picker multiple bind:value={draft.values.components} options={slugs} />
			</Field>
		</div>
		<Field
			name="args"
			label="Only with these arguments"
			group
			optional
			class="md:col-span-2"
			help="A regular expression that has to match the whole value, such as [1-9][0-9]G. An empty one means that the argument isn’t given, or is empty."
		>
			<PairsInput bind:value={draft.values.args} names={['Argument', 'Pattern']} />
		</Field>
		<div class="empty:hidden md:col-span-2" aria-live="polite">
			{#if asks}<Notice tone="warn">{asks}</Notice>{/if}
		</div>
	</fieldset>

	<fieldset class="grid grid-cols-1 gap-x-8 gap-y-5 border-t border-line pt-4 md:grid-cols-2">
		<legend class="sign pr-3 text-lg">The details</legend>
		{#if mayAllow(draft.values)}
			<Field name="maxPerIncident" label="How often before it asks" optional help={limitHelp(draft.values)}>
				<Input type="number" min="1" bind:value={draft.values.maxPerIncident} class="figures w-24!" />
			</Field>
		{/if}
		<Field name="autonomousEffect" label="In autonomous mode">
			<Select bind:value={draft.values.autonomousEffect} options={autonomous} />
		</Field>
		<Field name="name" label="Name" help="How the rule shows up in the log."><Input bind:value={draft.values.name} /></Field>
		<Field
			name="reason"
			label="Why"
			optional
			help="The responder reads this when the rule stops it, and so do people who are asked."
			class="md:col-span-2"
		>
			<Textarea rows={2} bind:value={draft.values.reason} />
		</Field>
	</fieldset>
	{@render children?.()}
</Form>
