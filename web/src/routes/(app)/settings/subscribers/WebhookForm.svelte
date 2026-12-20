<!-- Adds a webhook, then shows its signing key once with how to check it. -->
<script lang="ts">
	import { api, call, type CreatedWebhook } from '#lib/api/index.ts';
	import { shared } from '#lib/data/index.ts';
	import { Button, Checkbox, Field, Form, form, Input, Picker, SecretOnce } from '#lib/ui/index.ts';

	let { onsaved, onclose }: { onsaved: () => Promise<unknown>; onclose: () => void } = $props();

	let made = $state.raw<CreatedWebhook>();
	const draft = form({ url: '', components: [] as string[], internal: false }, async (values) => {
		made = await call(api.POST('/api/v1/webhooks', { body: values }));
		await onsaved();
	});
	const components = $derived(
		(shared.components.data ?? [])
			.filter((c) => c.public || draft.values.internal)
			.map((c) => ({ value: c.id, label: c.name, help: c.public ? 'Public' : 'Internal' }))
	);
</script>

{#if made}
	<div class="space-y-5">
		<SecretOnce
			secret={made.secret}
			label="The signing key"
			help="Firstline signs every delivery with this key, so the receiver can tell that it's real."
		/>
		<p class="text-ink-2">
			The header <code class="font-mono text-sm">X-Firstline-Signature</code> is sha256= and the HMAC of the
			<code class="font-mono text-sm">X-Firstline-Timestamp</code> header, a dot and the body. Receivers that don't check it work too.
		</p>
		<Button look="primary" onclick={onclose}>I've copied it</Button>
	</div>
{:else}
	<Form of={draft} submit="Add webhook" oncancel={onclose}>
		<Field
			name="url"
			label="Address"
			help="Firstline sends a small JSON message here whenever an incident or maintenance changes."
		>
			<Input type="url" mono bind:value={draft.values.url} />
		</Field>
		<Field name="components" label="Only about these components" optional help="None chosen means all of them.">
			<Picker multiple bind:value={draft.values.components} options={components} />
		</Field>
		<Checkbox
			bind:checked={draft.values.internal}
			label="Also send what isn't public"
			help="Internal incidents, with their real titles and components. Only for a place that's as private as this console."
		/>
	</Form>
{/if}
