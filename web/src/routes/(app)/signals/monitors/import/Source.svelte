<!-- What to do in the other tool, and what Firstline needs from it. Make a new one for another tool. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, ApiError, call, type Proposal } from '#lib/api/index.ts';
	import { can, type Provider } from '#lib/config/catalog.ts';
	import ProviderFields from '#lib/config/ProviderFields.svelte';
	import Steps from '#lib/config/Steps.svelte';
	import { channelConfig, startValues } from '#lib/people/channels.ts';
	import { Field, Form, form, invalid, Markdown } from '#lib/ui/index.ts';
	import FileInput from './FileInput.svelte';

	interface Props {
		provider: Provider;
		onfound: (list: Proposal[]) => void;
	}
	let { provider, onfound }: Props = $props();

	const MOST = 4 * 1024 ** 3;
	const takesFile = $derived(can(provider, 'file'));
	const guide = $derived(provider.display.guide);
	let file: File | undefined;

	const it = form(
		untrack(() => ({ ...startValues(provider), file: '' })),
		async (values) => {
			const at = { params: { path: { kind: provider.kind } } };
			if (!takesFile) {
				const settings = channelConfig(provider, values);
				onfound(
					await call(api.POST('/api/v1/monitor-imports/{kind}', { ...at, body: { settings } })).catch((error: unknown) => {
						throw error instanceof ApiError ? error.withFields((field) => field.replace(/^settings\./, '')) : error;
					})
				);
				return;
			}
			if (!file) throw invalid('file', 'Choose the file.');
			if (file.size > MOST) {
				const smaller = guide?.steps.find((step) => step.code)?.code?.text;
				throw invalid(
					'file',
					`It's larger than 4 GB.${smaller ? ` Firstline only needs the monitors. This makes a small copy with those: ${smaller}` : ''}`
				);
			}
			// A body that's a file goes out as it is, though the types only know text.
			const sent = file;
			onfound(
				await call(
					api.POST('/api/v1/monitor-imports/{kind}/file', {
						...at,
						body: sent.name,
						bodySerializer: () => sent,
						headers: { 'Content-Type': 'application/octet-stream' }
					})
				)
			);
		}
	);
</script>

{#if guide}
	<Steps steps={guide.steps} />
{/if}
<div class="mt-7 max-w-xl">
	<Form of={it} submit="Show what would come in">
		{#if takesFile}
			<Field name="file" label="Its file" {...guide && { help: guide.test.say }}>
				<FileInput
					accept=".db,.sqlite,.sqlite3"
					onpick={(picked) => {
						file = picked;
						it.values.file = picked?.name ?? '';
					}}
				/>
			</Field>
		{:else}
			<ProviderFields {provider} fields={provider.fields} bind:values={it.values} />
		{/if}
	</Form>
</div>
{#each guide?.notes ?? [] as note (note.say)}
	<div class="mt-6 max-w-prose text-ink-2"><Markdown text={note.say} /></div>
{/each}
