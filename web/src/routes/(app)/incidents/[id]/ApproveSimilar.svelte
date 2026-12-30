<!--
  Approves a call and others like it for as long as the incident is open. Every argument says how far it
  may vary, starting at "exactly this", with ready-made choices for people who don't write patterns.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, call as request, signing, Unsigned, type ToolCall } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import { argumentText } from '#lib/needs/collect.ts';
	import RequestedAction from '#lib/needs/RequestedAction.svelte';
	import { ANYTHING, patternInWords, patternProblem, suggestions } from '#lib/room/grant.ts';
	import { Dialog, Field, Form, form, Input, Notice, Select, toast } from '#lib/ui/index.ts';
	import { useRoom } from './room.svelte.ts';
	import { argumentsOf } from './story.ts';

	interface Props {
		call: ToolCall;
		/** The request was decided here, or turned out to be decided already. Loads how things are now. */
		ondecided: (id: string) => Promise<void>;
		onclose: () => void;
	}
	let { call, ondecided, onclose }: Props = $props();
	const room = useRoom();

	const OWN = 'own';
	// Read once, because the answer can come after someone closed the dialog and the call is gone from here.
	const { id, tool, args: given, approvalAction } = untrack(() => call);
	/** What would run. The server knows first when it changed, and then this has to be read again. */
	let action = $derived(call.approvalAction);
	const args = argumentsOf(given, approvalAction).map(({ name, value: raw, json }) => {
		const value = argumentText(raw, json);
		return { name, json, value, choices: suggestions(value) };
	});

	const approval = form(
		{
			patterns: Object.fromEntries(args.map((arg) => [arg.name, arg.choices[0]!.pattern])),
			own: Object.fromEntries(args.map((arg) => [arg.name, false]))
		},
		async ({ patterns }) => {
			const problems = Object.fromEntries(
				args.flatMap(({ name, value }) => {
					const problem = patternProblem({ value, pattern: patterns[name]! });
					return problem ? [[`grant.${name}`, problem]] : [];
				})
			);
			if (Object.keys(problems).length) throw new ApiError(422, 'A pattern needs another look.', problems);
			// What isn't widened is left out, because the server then takes exactly the approved value.
			const grant = Object.fromEntries(
				args.filter(({ name, choices }) => patterns[name] !== choices[0]!.pattern).map(({ name }) => [name, patterns[name]!])
			);
			try {
				await request(
					api.POST('/api/v1/toolcalls/{id}/decide', {
						params: { path: { id } },
						body: { approve: true, grant },
						fetch: signing(action)
					})
				);
			} catch (error) {
				if (error instanceof Unsigned && error.now) action = error.now;
				// Someone else decided, or something changed. The message says which, and the room shows how it is now.
				if (error instanceof ApiError && error.status === 409) void ondecided(id);
				throw error;
			}
			toast.ok(`Approved, and similar calls won't ask. The story will say how ${tool} went.`);
			await ondecided(id);
		}
	);

	function choose(name: string, choice: string) {
		approval.values.own[name] = choice === OWN;
		if (choice !== OWN) approval.values.patterns[name] = choice;
	}
	const wide = $derived(args.filter(({ name }) => approval.values.patterns[name] === ANYTHING).map((arg) => arg.name));
</script>

<Dialog
	open
	title="Approve this, and others like it"
	description="Until #{room.incident.number} is resolved, the responder can run a similar call without asking."
	{onclose}
>
	<Form of={approval} still look="call" submit="Approve and allow similar" ondone={onclose} oncancel={onclose}>
		<div>
			<RequestedAction call={{ ...call, approvalAction: action }} />
			<p class="mt-2 text-ink-2">
				{#if call.runnerId}Similar calls are only allowed on
					<strong class="font-semibold text-ink">{visible(names.runner(call.runnerId))}</strong>, and only with this tool.{:else}Similar
					calls are only allowed with this tool.{/if}
			</p>
		</div>

		{#each args as { name, json, value, choices } (name)}
			<div>
				<p class="mb-1.5 flex flex-wrap items-baseline gap-x-2">
					<span class="font-semibold">{visible(name)}</span>
					<span class="font-mono text-sm break-all text-ink-2">{visible(json)}</span>
				</p>
				<Select
					label="How far {name} may vary"
					value={approval.values.own[name] ? OWN : approval.values.patterns[name]!}
					onchange={(event) => choose(name, event.currentTarget.value)}
					options={[
						...choices.map((c) => ({ value: c.pattern, label: visible(c.label) })),
						{ value: OWN, label: 'A pattern I write myself' }
					]}
				/>
				{#if approval.values.own[name]}
					<Field
						name="grant.{name}"
						label="Pattern for {name}"
						class="mt-3"
						help="A regular expression that has to match the whole value."
						error={patternProblem({ value, pattern: approval.values.patterns[name]! })}
					>
						<Input mono bind:value={approval.values.patterns[name]} />
					</Field>
				{/if}
			</div>
		{:else}
			<p>It takes no arguments, so every call is the same.</p>
		{/each}

		{#if wide.length}
			<Notice tone="warn">
				With anything allowed for {wide.join(' and ')}, nobody looks at {wide.length === 1 ? 'that value' : 'those values'} before it
				runs.
			</Notice>
		{/if}
		<p class="text-ink-2">
			Allows <span class="font-mono text-sm text-ink">{visible(call.tool)}</span>{args.length ? ' where ' : '.'}
			{#each args as { name }, i (name)}
				{i ? ' and ' : ''}<span class="text-ink">
					{visible(name)}
					{visible(patternInWords(approval.values.patterns[name]!))}
				</span>{i === args.length - 1 ? '.' : ''}
			{/each}
			You can take this back at any time under “The responder”.
		</p>
	</Form>
</Dialog>
