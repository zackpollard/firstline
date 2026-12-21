<script lang="ts">
	import { reveal, readDiff, type Line } from './diff.ts';
	let { patch }: { patch: string } = $props();
	const diff = $derived(readDiff(patch));
</script>

{#snippet line(row: Line)}
	{#if row.sign}
		<div
			class={[
				'grid grid-cols-[5ch_2ch_minmax(0,1fr)] py-0.5 pr-1',
				row.sign === '+' && 'bg-ok-soft text-ok-text',
				row.sign === '-' && 'bg-bad-soft text-bad-text'
			]}
		>
			<span class="pr-2 text-right text-sm leading-6">{row.number}</span>
			<span aria-hidden="true" class="font-bold">{row.sign}</span>
			<code class="wrap-anywhere whitespace-pre-wrap">
				{#if row.sign !== ' '}<span class="sr-only">{row.sign === '+' ? 'Added' : 'Removed'}: </span>{/if}{row.text}
			</code>
		</div>
	{:else}
		<div class="bg-surface px-2 py-1 text-sm wrap-anywhere whitespace-pre-wrap text-ink-2">{row.text}</div>
	{/if}
{/snippet}
{#if diff}
	{#if diff.hidden}<p class="font-semibold">
			Invisible or bidirectional characters are shown as Unicode escapes, and so is a backslash that would look like one.
		</p>{/if}
	{#each diff.files as file}
		<h3 class="mt-3 mb-1 font-mono text-base font-semibold wrap-anywhere">{file.path}</h3>
		<div class="border-y border-line font-mono text-[0.9375rem] leading-6" dir="ltr">
			{#each file.rows as row}
				{#if Array.isArray(row)}
					<details>
						<summary class="cursor-pointer py-2 font-sans text-ink-2">{row.length} unchanged lines</summary>
						{#each row as item}{@render line(item)}{/each}
					</details>
				{:else}{@render line(row)}{/if}
			{/each}
		</div>
	{/each}
{:else}
	<p>
		Showing the full patch. Invisible or bidirectional characters are shown as Unicode escapes, and so is a backslash that would
		look like one.
	</p>
	<pre class="wrap-anywhere whitespace-pre-wrap">{reveal(patch)}</pre>
{/if}
