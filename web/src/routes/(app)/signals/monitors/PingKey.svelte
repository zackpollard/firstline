<!-- The one key that opens every heartbeat with a slug. Like an address, it's only shown right after it was made. -->
<script lang="ts">
	import { api, ApiError, call } from '#lib/api/index.ts';
	import { resource } from '#lib/data/index.ts';
	import { session } from '#lib/session.svelte.ts';
	import {
		Button,
		CodeBlock,
		confirm,
		Field,
		Form,
		form,
		Loadable,
		Managed,
		Notice,
		PasswordInput,
		SecretOnce,
		Time,
		toast
	} from '#lib/ui/index.ts';

	const key = resource((signal) => call(api.GET('/api/v1/ping-key', { signal })), { on: ['settings.changed'] });
	const address = (key: string) => `${location.origin}/ping/${key}/nightly-backup`;

	let made = $state<string>();
	let own = $state(false);

	const save = async (typed?: string) => {
		const saved = await call(api.PUT('/api/v1/ping-key', { body: typed ? { key: typed } : {} }));
		// What somebody typed, they know. Only a new one has to be shown.
		made = typed ? undefined : saved.key;
		own = false;
		await key.refresh();
	};
	const agreed = () =>
		confirm({
			title: 'Replace the ping key?',
			body: 'The old one stops working at once. Every job that reports with it needs the new one before its next report is due.',
			action: 'Replace key',
			danger: true
		});
	async function make() {
		if (!key.data?.hint || (await agreed())) await save();
	}

	const typed = form({ key: '' }, async (values) => {
		if (key.data?.hint && !(await agreed())) throw new ApiError(0, "The key wasn't replaced.");
		await save(values.key.trim());
		toast.ok('Jobs with that key can report now.');
	});
</script>

<div class="space-y-6">
	<p class="max-w-prose">
		With a ping key, many jobs can report without an address of their own. Each uses the key and the slug of its heartbeat:
	</p>
	<CodeBlock code={address(made ?? 'YOUR-PING-KEY')} label="Address with a ping key" wrap copy={false} />

	<Loadable from={key} rows={2}>
		{#snippet children({ hint, createdAt, managed })}
			{#if made}
				<SecretOnce secret={made} label="Your ping key" />
			{:else if hint}
				<p>
					There's a key that ends in <span class="font-mono text-sm">{hint}</span>{#if createdAt}, set <Time
							at={createdAt}
						/>{/if}.
				</p>
			{:else}
				<Notice title="There's no ping key yet">Jobs can only use the address of their own heartbeat.</Notice>
			{/if}

			{#if managed}
				<Managed look="notice" />
			{:else if session.can('admin') && !own}
				<div class="flex flex-wrap gap-2.5">
					<Button look={hint ? 'plain' : 'primary'} onclick={make}>{hint ? 'Replace it' : 'Make a key'}</Button>
					<Button onclick={() => void (own = true)}>Use one that jobs already have</Button>
				</div>
			{:else if own}
				<Form of={typed} submit="Use this key" oncancel={() => (own = false)}>
					<Field
						name="key"
						label="Ping key"
						help="From Healthchecks, it's in the project's settings. Its jobs then only need the new host, and not a new line each."
					>
						<PasswordInput autocomplete="off" bind:value={typed.values.key} />
					</Field>
				</Form>
			{/if}
		{/snippet}
	</Loadable>

	<p class="max-w-prose text-ink-2">
		A job can also make its own heartbeat: with <code class="font-mono text-sm whitespace-nowrap">?create=1</code> after the address,
		the first report makes one that's expected every day. Set its schedule afterwards.
	</p>
</div>
