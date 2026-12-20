<!-- A list of short texts typed one at a time, such as globs: Enter or a comma adds one. -->
<script lang="ts">
	import { controlStyle, currentField } from './form.svelte.ts';
	import Tags from './Tags.svelte';

	interface Props {
		value: string[];
		placeholder?: string;
		/** Off for words, on for patterns and names where every character counts. */
		mono?: boolean;
	}
	let { value = $bindable(), placeholder, mono = true }: Props = $props();
	const field = currentField();
	let typed = $state('');

	function add() {
		const added = typed.split(',').flatMap((text) => text.trim() || []);
		typed = '';
		value = [...new Set([...value, ...added])];
	}
</script>

<input
	{...field?.attributes}
	{placeholder}
	autocapitalize="none"
	spellcheck="false"
	enterkeyhint="done"
	bind:value={typed}
	onkeydown={(event) => {
		if ((event.key === 'Enter' && typed) || event.key === ',') {
			event.preventDefault();
			add();
		} else if (event.key === 'Backspace' && !typed) value = value.slice(0, -1);
	}}
	onblur={add}
	class={[controlStyle, mono && 'font-mono text-[0.95em]']}
/>
<Tags
	items={value.map((text) => ({ value: text, label: text }))}
	{mono}
	onremove={(text) => (value = value.filter((v) => v !== text))}
/>
