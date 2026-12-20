<!-- The form for one tool server. Its headers are never shown again, so changing them is a separate choice. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type McpBody, type McpServer } from '#lib/api/index.ts';
	import { slugify } from '#lib/format.ts';
	import { Button, Choice, Field, Form, form, Input, PairsInput, TagInput, toast } from '#lib/ui/index.ts';

	interface Props {
		server: McpServer | undefined;
		onsaved: (saved: McpServer) => Promise<unknown>;
		onclose: () => void;
	}
	let { server, onsaved, onclose }: Props = $props();

	let named = $state(untrack(() => !!server));
	let replacing = $state(untrack(() => !server));

	const draft = form(
		untrack(() => ({
			...{
				name: server?.name ?? '',
				slug: server?.slug ?? '',
				url: server?.url ?? '',
				readTools: [...(server?.readTools ?? [])]
			},
			...{ class: (server?.class ?? 'write') as McpBody['class'], headers: {} as Record<string, string> }
		})),
		async ({ headers, ...values }) => {
			const body: McpBody = { ...values, enabled: server?.enabled ?? true, ...(replacing && { headers }) };
			const saved = server
				? await call(api.PUT('/api/v1/mcp-servers/{id}', { params: { path: { id: server.id } }, body }))
				: await call(api.POST('/api/v1/mcp-servers', { body }));
			toast.ok(server ? `${saved.name} saved.` : `${saved.name} connected. Look at its tools to check that it answers.`);
			await onsaved(saved);
		}
	);
	const prefix = (name: string) => slugify(name).replaceAll('-', '_').slice(0, 32);

	const classes = [
		{
			value: 'read' as const,
			label: 'They only look',
			help: 'It may use all of them without asking, unless a rule says otherwise.'
		},
		{ value: 'operate' as const, label: 'They nudge things', help: 'Restarts and other things that can be undone.' },
		{
			value: 'write' as const,
			label: 'They change things',
			help: 'Data or configuration. The usual choice when you are not sure.'
		},
		{ value: 'dangerous' as const, label: 'They can do anything', help: 'Such as running commands that are passed to them.' }
	];
</script>

<Form of={draft} submit={server ? 'Save server' : 'Connect server'} ondone={onclose} oncancel={onclose}>
	<Field name="name" label="Name">
		<Input
			bind:value={
				() => draft.values.name,
				(name) => {
					draft.values.name = String(name ?? '');
					if (!named) draft.values.slug = prefix(draft.values.name);
				}
			}
		/>
	</Field>
	<Field name="url" label="Address" help="Where its MCP endpoint is, such as https://storage.example.com/mcp.">
		<Input type="url" mono bind:value={draft.values.url} />
	</Field>
	<Field
		name="slug"
		label="Prefix of its tools"
		help="Its tools show up as {draft.values.slug || 'prefix'}__name. Rules refer to them that way, so change it with care."
	>
		<Input
			mono
			bind:value={
				() => draft.values.slug,
				(slug) => {
					draft.values.slug = String(slug ?? '');
					named = true;
				}
			}
		/>
	</Field>
	{#if replacing}
		<Field
			name="headers"
			label="Headers"
			group
			optional
			help="Sent with every request, such as Authorization. They're stored encrypted."
		>
			<PairsInput secret bind:value={draft.values.headers} names={['Header', 'Value']} />
		</Field>
	{:else}
		<Field name="headers" label="Headers" group>
			<p class="text-ink-2">The stored ones are kept. Firstline doesn't show them.</p>
			<div class="mt-2"><Button size="small" onclick={() => void (replacing = true)}>Enter new ones</Button></div>
		</Field>
	{/if}
	<Field name="class" label="What its tools do" group help="Your rules go by this.">
		<Choice bind:value={draft.values.class} options={classes} />
	</Field>
	{#if draft.values.class !== 'read'}
		<Field
			name="readTools"
			label="Except these, which only look"
			optional
			help="Names or patterns without the prefix, such as list_*. Press Enter after each."
		>
			<TagInput bind:value={draft.values.readTools} />
		</Field>
	{/if}
</Form>
