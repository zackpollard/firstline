<!-- When something happened or will: "4 min ago", with the exact time on hover. -->
<script lang="ts">
	import { slowClock } from '#lib/clock.svelte.ts';
	import { clockTime, dateAndTime, exactTime, lasting, relativeTime } from '#lib/format.ts';

	interface Props {
		at: string | Date;
		/**
		 * `relative` suits most places. `clock` is "03:12", for timelines where entries are compared.
		 * `full` is "20 Dec, 03:12", for schedules. `lasting` is "for 4 min", after a state that began then.
		 */
		as?: 'relative' | 'clock' | 'full' | 'lasting';
		class?: string;
	}
	let { at, as = 'relative', class: classes = '' }: Props = $props();

	const text = $derived.by(() => {
		if (as === 'clock') return clockTime(at);
		if (as === 'full') return dateAndTime(at);
		return as === 'lasting' ? lasting(at, slowClock.now) : relativeTime(at, slowClock.now);
	});
</script>

<time
	datetime={new Date(at).toISOString()}
	title={exactTime(at)}
	class={['whitespace-nowrap', (as === 'clock' || as === 'full') && 'figures', classes]}
>
	{text}
</time>
