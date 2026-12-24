<!-- What's in one thing that a plugin offers, as plain text. Longer ones are folded, and `folded` ones always. -->
<script lang="ts">
	import { visible } from '#lib/format.ts';
	import { CodeBlock } from '#lib/ui/index.ts';

	let { text, label, what, folded = false }: { text: string; label: string; what: string; folded?: boolean } = $props();
	const lines = $derived(text.trimEnd().split('\n'));
</script>

{#if lines.length <= 2 && !folded}
	<p class="mt-1.5 max-w-prose text-sm wrap-anywhere whitespace-pre-line text-ink-2">{visible(lines.join('\n'))}</p>
{:else}
	<details class="mt-1.5">
		<summary class="inline-block cursor-pointer text-sm text-ink-2 hover:text-ink">
			<span class="underline underline-offset-4">{what}</span><span class="sr-only">: {label}</span>
		</summary>
		<CodeBlock class="mt-2" wrap copy={false} code={text.trimEnd()} {label} />
	</details>
{/if}
