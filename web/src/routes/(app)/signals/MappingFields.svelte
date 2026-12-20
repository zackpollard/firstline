<!--
  How to read another tool's JSON, for sources of the kind "something else". It's folded away for people
  who write the messages themselves and can follow the example. The message underneath is read with the
  fields as they are now, so mistakes show up before anything is sent.
-->
<script lang="ts">
	import { untrack } from 'svelte';
	import { exampleMessage, mappingConfig, readMessage, type Mapping } from '#lib/config/webhook.ts';
	import { visible } from '#lib/format.ts';
	import { Field, Input, Status, TagInput, Textarea } from '#lib/ui/index.ts';

	let { value = $bindable(), error }: { value: Mapping; error: string | undefined } = $props();

	let open = $state(untrack(() => Object.keys(mappingConfig(value)).length > 0));
	$effect(() => {
		if (error) open = true;
	});

	const example = $derived(JSON.stringify(exampleMessage(value), null, 2));
	let own = $state<string>();
	const read = $derived(readMessage(value, own ?? example));

	const paths: {
		name: 'key' | 'state' | 'name' | 'summary' | 'url' | 'time' | 'labels' | 'arrayPath';
		label: string;
		help: string;
	}[] = untrack(() => [
		{ name: 'key', label: 'Which check', help: 'Stays the same for the same thing.' },
		{ name: 'state', label: 'Its state', help: 'Holds one of the words below.' },
		{ name: 'name', label: 'Name', help: 'What to call it.' },
		{ name: 'summary', label: 'What happened', help: 'One line of text.' },
		{ name: 'url', label: 'Link', help: 'Where to read more.' },
		{ name: 'time', label: 'Time', help: 'When it happened.' },
		{ name: 'labels', label: 'Labels', help: 'Names and values for rules.' },
		{ name: 'arrayPath', label: 'List', help: 'Only if one message holds several.' }
	]);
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
		<Field label="Words that mean trouble" help="Upper or lower case doesn't matter. Press Enter after each.">
			<TagInput bind:value={value.firing} />
		</Field>
		<Field label="Words that mean it's fine"><TagInput bind:value={value.ok} /></Field>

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
