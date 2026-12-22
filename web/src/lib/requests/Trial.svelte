<!-- Sends one saved request. A dialog makes a new one each time, so a late answer never shows under another request. -->
<script lang="ts">
	import { api, call, type Request as NamedRequest } from '#lib/api/index.ts';
	import { Button, Field, Input, Select } from '#lib/ui/index.ts';

	let { row, revision }: { row: NamedRequest; revision: string } = $props();
	let args = $state<Record<string, string>>({});
	let result = $state('');

	async function run() {
		result = '';
		const answer = await call(
			api.POST('/api/v1/requests/{name}/try', { params: { path: { name: row.name } }, body: { revision, args } })
		);
		result = answer.output + (answer.missing?.length ? '\nNo match for ' + answer.missing.join(', ') : '');
	}
</script>

<div class="grid gap-4">
	<p class="break-all">{row.method} {row.url}</p>
	{#if row.runner}<p>Sent from {row.runner}</p>{/if}
	{#each Object.entries(row.args ?? {}) as [name, arg] (name)}
		<Field label="{name} · {arg.description}">
			{#if arg.values}
				<Select
					options={[
						{ value: undefined, label: 'Choose a value' },
						...[...new Set(arg.values)].map((value) => ({ value, label: value || 'Empty' }))
					]}
					bind:value={() => args[name], (next) => (args[name] = next!)}
				/>
			{:else}
				<Input bind:value={() => args[name] ?? '', (next) => (args[name] = String(next ?? ''))} />
			{/if}
		</Field>
	{/each}
	<p>This sends the saved request once, including its secrets. It can change the app.</p>
	<Button look="primary" onclick={run}>Send once</Button>
	<pre role="status" class="whitespace-pre-wrap break-all">{result}</pre>
</div>
