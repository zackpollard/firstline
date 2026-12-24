<!-- Only there in the last week of a sign-in, so that nobody has to sign in at night with a page to look into. -->
<script lang="ts">
	import { slowClock } from '#lib/clock.svelte.ts';
	import { session } from '#lib/session.svelte.ts';
	import Button from '#lib/ui/Button.svelte';
	import Time from '#lib/ui/Time.svelte';

	const WEEK = 7 * 86_400_000;
	const ends = $derived(session.me.signInEnds);
</script>

{#if ends && Date.parse(ends) - slowClock.now < WEEK}
	<div class="flex items-center gap-3 border-b border-line bg-sunken px-4 py-2 md:px-8">
		<p class="min-w-0 flex-1">
			<strong class="font-semibold">Your sign-in here ends on <Time at={ends} as="full" />.</strong> Sign in again before a page wakes
			you.
		</p>
		<Button size="small" onclick={() => session.signInAgain()}>Sign in again</Button>
	</div>
{/if}
