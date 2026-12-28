<!-- Runs one of the responder's tools by hand, through the same rules and into the same story. -->
<script lang="ts">
	import { api, ApiError, call as request, type ToolCall, type ToolSpec } from '#lib/api/index.ts';
	import { resource, shared } from '#lib/data/index.ts';
	import { visible } from '#lib/format.ts';
	import {
		Button,
		Checkbox,
		Dialog,
		Empty,
		Field,
		Form,
		form,
		Input,
		Loadable,
		LogBlock,
		Notice,
		Picker,
		Select,
		Status,
		Textarea
	} from '#lib/ui/index.ts';
	import CallStatus from '#lib/parts/CallStatus.svelte';
	import { aftermath, mayHaveRun, spoke } from '#lib/room/calls.ts';
	import { word } from '#lib/words.ts';
	import { named, useRoom } from './room.svelte.ts';
	import { addedArguments, fieldsOf, hostsFor, needsReason, onHost, toArguments, valueOf, type ToolValues } from './toolform.ts';

	let { onclose }: { onclose: () => void } = $props();
	const room = useRoom();
	const tools = resource((signal) => request(api.GET('/api/v1/tools', { signal })));

	let result = $state.raw<ToolCall>();
	const run = form(
		{ duringDeployment: false, tool: null as string | null, runner: '', reason: '', args: {} as ToolValues },
		async (values) => {
			const tool = find(values.tool, values.runner);
			if (!tool) throw new ApiError(422, 'Choose a tool.', { tool: 'Choose a tool.' });
			const { args, problems } = toArguments(fieldsOf(tool), values.args);
			const added = addedArguments(tool);
			const wrong = {
				...Object.fromEntries(Object.entries(problems).map(([name, text]) => [`args.${name}`, text])),
				...(hosts && !values.runner && { runner: 'Choose where it runs.' }),
				...(needsReason(tool) && !values.reason.trim() && { reason: 'Say why, for whoever reads the story later.' })
			};
			const count = Object.keys(wrong).length;
			if (count) throw new ApiError(422, count === 1 ? Object.values(wrong)[0]! : `${count} things need fixing first.`, wrong);
			try {
				result = await request(
					api.POST('/api/v1/incidents/{id}/tools/{tool}', {
						params: { path: { id: room.id, tool: tool.name } },
						body: {
							args: {
								...args,
								...(values.duringDeployment ? { duringDeployment: true } : {}),
								...(added.runner && { [added.runner]: values.runner }),
								...(added.reason && values.reason.trim() && { [added.reason]: values.reason })
							}
						}
					})
				);
			} catch (error) {
				if (error instanceof ApiError && !mayHaveRun(error)) throw onFields(error);
				void room.refresh();
				throw new ApiError(
					error instanceof ApiError ? error.status : 0,
					`No result came back, so ${tool.name} may have run. Look in the story before you run it again.`
				);
			}
			await room.refresh();
		}
	);

	/** A tool as the chosen host has it. */
	function find(name: string | null | undefined, host = ''): ToolSpec | undefined {
		const listed = tools.data?.find((t) => t.name === name);
		const own = shared.runners.data?.find((r) => r.online && r.name === host)?.tools.find((t) => t.name === name);
		return listed && onHost(listed, own);
	}

	const tool = $derived(find(run.values.tool, run.values.runner));
	const fields = $derived(tool ? fieldsOf(tool) : []);
	const hosts = $derived(tool && hostsFor(tool));
	const isScript = $derived(tool?.name.startsWith('script_'));

	function choose(name: string | null | undefined) {
		run.values.tool = name ?? null;
		const listed = find(name);
		const offered = listed && hostsFor(listed);
		run.values.duringDeployment = false;
		run.values.runner = offered?.length === 1 ? offered[0]! : '';
		run.values.args = {};
		result = undefined;
	}

	/** Another host's script of the same name can take other arguments, so what was typed for this one goes. */
	function move(host: string) {
		const [before, after] = [tool, find(run.values.tool, host)];
		run.values.runner = host;
		if (isScript && after && JSON.stringify(before?.schema) !== JSON.stringify(after.schema)) run.values.args = {};
	}

	/** Spaces around a value, or nothing at all, wouldn't show. */
	const shown = (choice: string) => (choice && choice === choice.trim() ? visible(choice) : `“${visible(choice)}”`);

	/** The server names an argument by itself. In this form the arguments are together under `args`. */
	function onFields(error: ApiError) {
		const known = new Set(fields.map((f) => f.name));
		return new ApiError(
			error.status,
			error.message,
			Object.fromEntries(Object.entries(error.fields).map(([name, text]) => [known.has(name) ? `args.${name}` : name, text]))
		);
	}

	// Bookkeeping tools do what this page has its own controls for, and only the responder looks for keys.
	const offered = (list: ToolSpec[]) => list.filter((t) => t.class !== 'platform' && t.name !== 'find_key');
	const ran = $derived(result && named(result.tool, result.runnerId));
	const after = $derived(result && aftermath(result));
</script>

<Dialog
	open
	title="Run a tool"
	description="The same tools, rules and records as the responder's. The result goes in the story for everyone here to see."
	{onclose}
>
	<Loadable from={tools} rows={3}>
		{#snippet children(list)}
			{#if offered(list).length}
				<Form of={run} submit={tool ? `Run ${tool.name}` : 'Run it'} ondone={() => {}} oncancel={result ? undefined : onclose}>
					<Field name="tool" label="Tool">
						<Picker
							bind:value={() => run.values.tool, choose}
							options={offered(list).map((t) => ({
								value: t.name,
								label: t.name,
								help: `${word('toolClass', t.class).label}. ${visible(t.description).slice(0, 160)}`
							}))}
						/>
					</Field>
					{#if tool}
						<p class="flex flex-wrap items-baseline gap-x-3 gap-y-1">
							<Status group="toolClass" value={tool.class} />
							<span class="text-ink-2">{word('toolClass', tool.class).means}</span>
						</p>
						{#if isScript && run.values.runner}<p class="wrap-anywhere">{visible(tool.description)}</p>{/if}
						{#if hosts}
							{#if hosts.length}
								<Field name="runner" label="On which host">
									<Select
										bind:value={() => run.values.runner, move}
										options={[
											...(hosts.length > 1 ? [{ value: '', label: 'Choose one', disabled: true }] : []),
											...hosts.map((name) => ({ value: name, label: name }))
										]}
									/>
								</Field>
							{:else}
								<Notice tone="warn">No runner that has this tool is connected right now.</Notice>
							{/if}
						{/if}
						{#if tool.name === 'docker_restart' || tool.name === 'docker_stop'}
							<Notice tone="warn">
								Interrupting a deployment or migration can damage data. Check the container and project logs first.
							</Notice>
							<Checkbox
								label="Proceed even if health is starting or a deployment is in progress"
								bind:checked={run.values.duringDeployment}
							/>
						{/if}
						{#each isScript && !run.values.runner ? [] : fields as field (field.name)}
							{#if field.type === 'boolean'}
								<Checkbox
									bind:checked={() => valueOf(field, run.values.args) === true, (on) => (run.values.args[field.name] = on)}
									label={visible(field.name)}
									help={visible(field.help)}
								/>
							{:else}
								{const value = {
									get: () => String(valueOf(field, run.values.args) ?? ''),
									set: (text: string | number | null | undefined) => void (run.values.args[field.name] = String(text ?? ''))
								}}
								<Field
									name="args.{field.name}"
									label={visible(field.name)}
									optional={!field.required}
									help={[visible(field.help), field.type === 'list' && 'One on each line.', field.type === 'json' && 'As JSON.']
										.filter(Boolean)
										.join(' ')}
								>
									{#if field.type === 'choice'}
										<Select
											bind:value={() => valueOf(field, run.values.args), (choice) => (run.values.args[field.name] = choice)}
											options={[
												{ value: null, label: 'Choose one' },
												...field.choices.map((c) => ({ value: c, label: shown(c) }))
											]}
										/>
									{:else if tool.name === 'run_command' && field.name === 'command'}
										<Textarea mono rows={6} spellcheck={false} bind:value={value.get, value.set} />
									{:else if field.type === 'list' || field.type === 'json'}
										<Textarea mono rows={2} bind:value={value.get, value.set} />
									{:else}
										<Input mono inputmode={field.type === 'number' ? 'decimal' : undefined} bind:value={value.get, value.set} />
									{/if}
								</Field>
							{/if}
						{/each}
						{#if addedArguments(tool).reason}
							<Field
								name="reason"
								label="Why"
								optional={!needsReason(tool)}
								help={needsReason(tool)
									? 'One sentence for the story.'
									: 'Only needed for something that isn’t on the host’s list. One sentence for the story.'}
							>
								<Input bind:value={run.values.reason} maxlength={1000} />
							</Field>
						{/if}
					{/if}
				</Form>
				{#if result && ran}
					<div
						{@attach (node) => node.scrollIntoView({ block: 'nearest' })}
						class="mt-6 border-t-2 border-ink pt-4"
						aria-live="polite"
					>
						<p class="mb-2.5 flex flex-wrap items-baseline gap-x-3">
							<CallStatus call={result} /><span class="font-mono text-sm">{visible(ran)}</span>
						</p>
						{#if after}<p class="mb-2.5 font-semibold">{visible(after)}</p>{/if}
						{#if result.status === 'denied'}<p>{visible(result.decisionWhy)}</p>
						{:else if spoke(result)}<LogBlock text={result.output} label="Output of {ran}" error={result.isError} />{/if}
						<div class="mt-4"><Button onclick={onclose}>Done</Button></div>
					</div>
				{/if}
			{:else}
				<Empty title="No tools to run">
					Tools come from runners on your hosts and from tool servers you connect. None is connected now.
				</Empty>
			{/if}
		{/snippet}
	</Loadable>
</Dialog>
