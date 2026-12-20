<!-- Filters as you type. `value` follows after a short pause, so it can drive a request directly. -->
<script lang="ts">
	import Search from '@lucide/svelte/icons/search';
	import { onDestroy } from 'svelte';
	import { controlStyle } from './form.svelte.ts';

	interface Props {
		value: string;
		/** What it searches: "Search incidents". */
		label: string;
		/** 0 filters at once, for lists that are already loaded. */
		pause?: number;
		class?: string;
	}
	let { value = $bindable(), label, pause = 250, class: classes = '' }: Props = $props();

	let timer: ReturnType<typeof setTimeout> | undefined;
	function typed(text: string) {
		clearTimeout(timer);
		if (pause === 0) value = text;
		else timer = setTimeout(() => (value = text), pause);
	}
	onDestroy(() => clearTimeout(timer));
</script>

<div class={['relative', classes]}>
	<Search class="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-ink-2" />
	<input
		type="search"
		aria-label={label}
		placeholder={label}
		{value}
		oninput={(event) => typed(event.currentTarget.value)}
		class={[controlStyle, 'pl-9']}
	/>
</div>
