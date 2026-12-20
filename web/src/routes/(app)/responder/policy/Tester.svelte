<!-- "What would happen if it tried this": asks the server, which judges by the rules as they are saved. -->
<script lang="ts">
	import { api, ApiError, call, type PolicyAnswer, type PolicyRule, type ToolSpec } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import type { Effect, Mode } from '#lib/people/rules.ts';
	import { isHost, toolArgs, toolFields } from '#lib/people/tool-fields.ts';
	import { Checkbox, Field, Form, form, Input, invalid, Picker, Section, Select, Status, Textarea } from '#lib/ui/index.ts';
	import { options, word } from '#lib/words.ts';

	interface Props {
		tools: readonly ToolSpec[];
		rules: readonly PolicyRule[];
		/** Told which rule decided, so the list can point at it. */
		ondecided: (ruleId: string | undefined) => void;
	}
	let { tools, rules, ondecided }: Props = $props();

	let answer = $state.raw<{ for: string; said: PolicyAnswer }>();
	const mode = $derived(shared.settings.data?.responder.mode ?? 'assist');
	// An answer counts only for the question on screen, the rules as they are, and the mode it was asked for.
	const asked = (values: object, inMode: Mode, all: readonly PolicyRule[]) => JSON.stringify([values, inMode, all]);

	const what = form(
		{ tool: null as string | null, mode: '' as Mode | '', incidentId: '', args: {} as Record<string, string | boolean> },
		async (values) => {
			if (!values.tool) throw invalid('tool', 'Choose a tool.');
			const empty = fields.find((field) => field.required && field.type !== 'boolean' && !values.args[field.name]);
			if (empty) throw invalid(`args.${empty.name}`, 'Fill this in.');
			let args: Record<string, unknown>;
			try {
				args = toolArgs(fields, values.args);
			} catch {
				throw invalid('args', "One of the values isn't valid JSON.");
			}
			const body = {
				tool: values.tool,
				mode: values.mode || mode,
				args,
				...(values.incidentId && { incidentId: values.incidentId })
			};
			const question = asked(values, mode, rules);
			try {
				answer = { for: question, said: await call(api.POST('/api/v1/policy/test', { body })) };
			} catch (error) {
				if (!(error instanceof ApiError)) throw error;
				// The server names an argument by itself, and here they all sit under `args`.
				const named = Object.entries(error.fields).map(([name, text]) => [name in values ? name : `args.${name}`, text]);
				throw new ApiError(error.status, error.message, Object.fromEntries(named), { cause: error });
			}
		}
	);
	const spec = $derived(tools.find((t) => t.name === what.values.tool));
	const fields = $derived(toolFields(spec?.schema));
	const current = $derived(answer?.for === asked(what.values, mode, rules) ? answer.said : undefined);
	$effect(() => ondecided(current?.ruleId || undefined));

	const incidents = $derived([
		{ value: '', label: 'None of them' },
		...(shared.overview.data?.incidents ?? []).map((i) => ({ value: i.id, label: `#${i.number} ${i.title}` }))
	]);
	const heading: Record<Effect, string> = { allow: 'It would run', ask: 'It would ask first', deny: 'It would be refused' };
	const place = $derived(current ? rules.findIndex((r) => r.id === current.ruleId) : -1);
</script>

<Section title="What would happen" help="Try an action against the rules. Nothing runs and nobody is asked.">
	<Form of={what} look="plain" submit="See what would happen">
		<Field name="tool" label="If it used">
			<Picker
				bind:value={
					() => what.values.tool,
					(tool) => {
						what.values.tool = tool;
						what.values.args = {};
					}
				}
				options={tools.map((t) => ({
					value: t.name,
					label: t.name,
					help: `${word('toolClass', t.class).label}. ${t.description}`
				}))}
			/>
		</Field>
		{#each fields as field (`${spec?.name} ${field.name}`)}
			{#if field.type === 'boolean'}
				<Checkbox
					label={field.name}
					{...field.help && { help: field.help }}
					bind:checked={() => what.values.args[field.name] === true, (on) => (what.values.args[field.name] = on)}
				/>
			{:else}
				<Field
					name="args.{field.name}"
					label={isHost(field, fields) ? 'On host' : field.name}
					help={field.help}
					optional={!field.required}
				>
					{#if field.type === 'choice'}
						<Select
							bind:value={() => String(what.values.args[field.name] ?? ''), (next) => (what.values.args[field.name] = next)}
							options={[
								{ value: '', label: 'Choose' },
								...field.options.map((option) => ({ value: String(option), label: String(option) }))
							]}
						/>
					{:else if field.type === 'json'}
						<Textarea
							mono
							rows={2}
							bind:value={() => String(what.values.args[field.name] ?? ''), (next) => (what.values.args[field.name] = next ?? '')}
						/>
					{:else}
						<Input
							mono
							type={field.type === 'number' ? 'number' : 'text'}
							bind:value={
								() => String(what.values.args[field.name] ?? ''), (next) => (what.values.args[field.name] = String(next ?? ''))
							}
						/>
					{/if}
				</Field>
			{/if}
		{/each}
		<div class="grid grid-cols-1 gap-5 sm:grid-cols-2 lg:grid-cols-1 xl:grid-cols-2">
			<Field name="mode" label="In mode">
				<Select
					bind:value={() => what.values.mode || mode, (next) => (what.values.mode = next)}
					options={options('mode').map((o) => ({ ...o, label: o.value === mode ? `${o.label} (now)` : o.label }))}
				/>
			</Field>
			<Field
				name="incidentId"
				label="During incident"
				help={what.values.incidentId
					? undefined
					: 'Without one only the rules decide. For real the responder can only change things during an open incident.'}
			>
				<Select bind:value={what.values.incidentId} options={incidents} />
			</Field>
		</div>
	</Form>
	<div aria-live="polite">
		{#if current}
			<div class="mt-6 border-t border-line pt-4">
				<p class="sign text-2xl">{heading[current.effect as Effect]}</p>
				<p class="mt-1"><Status group="effect" value={current.effect as Effect} /></p>
				<p class="mt-2 max-w-prose text-ink-2">
					{visible(current.why)}
					{#if place >= 0}Rule {place + 1} decides.{/if}
				</p>
			</div>
		{/if}
	</div>
</Section>
