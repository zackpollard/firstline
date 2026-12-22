<!-- Makes the command that connects a host, then waits with you until it has. -->
<script lang="ts">
	import { api, call, type CreatedRunnerToken } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { toolsOf } from '#lib/requests/runners.ts';
	import { Button, CodeBlock, Dialog, Field, Form, form, Glyph, Input, Notice, PairsInput, Select, Time } from '#lib/ui/index.ts';

	let { open = $bindable(), onchanged }: { open: boolean; onchanged: () => Promise<unknown> } = $props();

	let made = $state.raw<CreatedRunnerToken>();
	const host = form({ name: '', ttlMinutes: 60, labels: {} as Record<string, string> }, async (values) => {
		made = await call(api.POST('/api/v1/runner-tokens', { body: values }));
		await onchanged();
	});
	const arrived = $derived(made && shared.runners.data?.find((r) => r.name === made!.token.name && r.online && !r.revokedAt));

	function closed() {
		made = undefined;
		host.reset({ name: '', ttlMinutes: 60, labels: {} });
	}
	const lives = [
		{ value: 15, label: '15 minutes' },
		{ value: 60, label: 'An hour' },
		{ value: 1440, label: 'A day' },
		{ value: 10_080, label: 'A week' }
	];
</script>

<Dialog bind:open onclose={closed} size={made ? 'wide' : 'normal'} title={made ? `Connect ${made.token.name}` : 'Enrol a host'}>
	{#if made}
		<div class="space-y-5">
			<p>
				Run this on {made.token.name}. It starts a runner with Docker, which connects to Firstline by itself, so the host needs no
				open port. The command works once, until <Time at={made.token.expiresAt} as="full" />.
			</p>
			<CodeBlock code={made.command} label="Command for {made.token.name}" />
			<div aria-live="polite">
				{#if arrived}
					<Notice tone="ok" title="{arrived.name} is connected">
						It offers {toolsOf(arrived).length} tools. A new runner only looks at things. What else it may do is set in its own file
						on that host.
					</Notice>
				{:else}
					<p class="flex items-center gap-2.5 text-ink-2">
						<Glyph shape="live" class="text-work" />Waiting for {made.token.name} to connect. You can close this; it carries on.
					</p>
					<Notice tone="warn" class="mt-4">Copy the command now. It holds a token that Firstline can't show again.</Notice>
				{/if}
			</div>
			<Button look={arrived ? 'primary' : 'plain'} onclick={() => ((open = false), closed())}>Done</Button>
		</div>
	{:else}
		<Form of={host} submit="Make the command" oncancel={() => (open = false)}>
			<p class="-mb-1">
				A runner is a small program on a host. Through it the responder reads logs and restarts containers there, within your
				rules.
			</p>
			<Field name="name" label="Name of the host" help="Lowercase letters, digits and dashes, such as atlas.">
				<Input mono bind:value={host.values.name} />
			</Field>
			<Field name="labels" label="Labels" group optional help="To tell hosts apart, such as site: garage.">
				<PairsInput bind:value={host.values.labels} names={['Label', 'Value']} />
			</Field>
			<Field name="ttlMinutes" label="The command works for">
				<Select bind:value={host.values.ttlMinutes} options={lives} />
			</Field>
		</Form>
	{/if}
</Dialog>
