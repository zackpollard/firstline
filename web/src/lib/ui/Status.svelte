<!--
  A status from the API as a shape and a word. The group decides which values are allowed:

      <Status group="severity" value={incident.severity} />

  `chip` gives it a background, for the one status that matters most in a row or a header.
-->
<script lang="ts" generics="G extends WordGroup">
	import { word, type words, type WordGroup } from '#lib/words.ts';
	import Glyph from './Glyph.svelte';
	import { toneMark, toneSoft, toneText } from './tones.ts';

	interface Props {
		group: G;
		value: keyof (typeof words)[G];
		look?: 'plain' | 'chip' | 'glyph';
		/** Replaces the usual word, for example with the public wording. */
		label?: string;
		class?: string;
	}
	let { group, value, look = 'plain', label, class: classes = '' }: Props = $props();

	const it = $derived(word(group, value));
	const text = $derived(label ?? it.label);
</script>

{#if look === 'glyph'}
	<span class={['inline-flex align-[-0.125em]', toneMark[it.tone], classes]} title={text} role="img" aria-label={text}>
		<Glyph shape={it.shape} />
	</span>
{:else}
	<span
		title={it.means}
		class={[
			// The shape comes first, so its lower edge would line up with the text around this. The hidden letter does instead.
			"inline-flex items-center gap-[0.45em] font-medium whitespace-nowrap before:invisible before:-mr-[0.45em] before:w-0 before:content-['x']",
			look === 'chip' ? ['rounded-sm px-2 py-0.5', toneSoft[it.tone]] : toneText[it.tone],
			classes
		]}
	>
		<Glyph shape={it.shape} class={toneMark[it.tone]} />{text}
	</span>
{/if}
