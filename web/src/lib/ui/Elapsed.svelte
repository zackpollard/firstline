<!-- How long something has taken, or took: "12m 04s". It counts up while there's no end. -->
<script lang="ts">
	import { fastClock } from '#lib/clock.svelte.ts';
	import { duration } from '#lib/format.ts';

	interface Props {
		since: string | Date;
		until?: string | Date | null | undefined;
		class?: string;
	}
	let { since, until, class: classes = '' }: Props = $props();

	const end = $derived(until ? new Date(until).getTime() : fastClock.now);
	const text = $derived(duration(end - new Date(since).getTime()));
</script>

<span class={['figures whitespace-nowrap', classes]}>{text}</span>
