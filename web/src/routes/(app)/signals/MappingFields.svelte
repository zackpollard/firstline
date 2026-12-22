<!--
  How to read another tool's JSON, for sources of the kind "something else". It's folded away for people
  who write the messages themselves and can follow the example. The message underneath is read with the
  fields as they are now, so mistakes show up before anything is sent.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import type { ProviderField } from '#lib/config/catalog.ts';
	import { exampleMessage, mappingConfig, mappingFields, readMessage, type Mapping } from '#lib/config/webhook.ts';
	import { visible } from '#lib/format.ts';
	import { Field, Input, Status, TagInput, Textarea } from '#lib/ui/index.ts';

	type WordsName = 'firing' | 'ok';
	type PathName = Exclude<keyof Mapping, WordsName>;

	let { value = $bindable(), error }: { value: Mapping; error: string | undefined } = $props();

	let open = $state(untrack(() => Object.keys(mappingConfig(value)).length > 0));
	$effect(() => {
		if (error) open = true;
	});

	const example = $derived(JSON.stringify(exampleMessage(value), null, 2));
	let own = $state<string>();
	const read = $derived(readMessage(value, own ?? example));

	const paths = mappingFields.filter((f) => f.type !== 'strings') as (ProviderField & { name: PathName })[];
	const words = mappingFields.filter((f) => f.type === 'strings') as (ProviderField & { name: WordsName })[];
</script>

<details bind:open class="border-y border-line">
	<summary class="py-3 font-semibold">It sends its own kind of message</summary>
	<div class="flex flex-col gap-5 pb-5">
		<Field name="config" label="Where things are in its messages" help="Use dots to go deeper: device.name." group>
			<div class="grid grid-cols-2 gap-x-4 gap-y-4">
				{#each paths as path (path.name)}
					<label class="block min-w-0">
						<span class="block text-sm text-ink-2">{path.label}</span>
						<Input id={undefined} aria-describedby={undefined} aria-required={undefined} mono bind:value={value[path.name]} />
						<span class="mt-1 block text-sm text-ink-3">{path.help}</span>
					</label>
				{/each}
			</div>
		</Field>
		{#each words as { name, label, help } (name)}
			<Field {label} {...help && { help }}><TagInput bind:value={value[name]} /></Field>
		{/each}

		<Field label="Try it with a message" optional>
			{#snippet help()}
				<span role="status">
					{#if 'problem' in read}<span class="font-medium text-bad-text">{read.problem}</span>
					{:else if !read.heard.length}The list is empty, so nothing would happen.
					{:else}
						Firstline would read
						{#each read.heard as heard, i (i)}{i ? ', ' : ''}<span class="font-semibold text-ink">{visible(heard.name)}</span>
							<Status group="checkState" value={heard.state} />{/each}
					{/if}
				</span>
			{/snippet}
			<Textarea mono rows={7} bind:value={() => own ?? example, (next) => (own = next)} />
		</Field>
	</div>
</details>
