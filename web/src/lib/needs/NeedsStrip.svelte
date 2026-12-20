<!--
  The one orange thing on the screen. It's there when Firstline needs this person and gone when it
  doesn't, so a glance answers the question. At the top on wide screens, by the thumb on phones.
-->
<script lang="ts">
	import ArrowRight from '@lucide/svelte/icons/arrow-right';
	import { plural } from '#lib/format.ts';
	import { headline, incidentOf, needs, shortHeadline } from './needs.svelte.ts';

	const group = $derived(needs.groups[0]);
	const incident = $derived(group && incidentOf(group.incidentId));
	const elsewhere = $derived(needs.groups.length - 1);
	const said = $derived.by(() => {
		if (needs.count) return `${plural(needs.count, 'thing')} ${needs.count === 1 ? 'needs' : 'need'} you`;
		return needs.sure ? 'Nothing needs you' : '';
	});

	// The app's icon shows the count too, where the system supports it.
	$effect(() => {
		if (!('setAppBadge' in navigator)) return;
		void navigator.setAppBadge(needs.count).catch(() => {});
	});
</script>

<p class="sr-only" role="status">{said}</p>

{#if needs.count && group}
	<button
		type="button"
		onclick={() => (needs.open = true)}
		aria-haspopup="dialog"
		class="group sticky top-0 z-30 flex w-full items-stretch bg-call text-left text-on-call focus-visible:outline-offset-[-5px] focus-visible:outline-on-call
			max-md:fixed max-md:inset-x-0 max-md:top-auto max-md:bottom-(--bottom-bar) motion-safe:animate-[rise_.2s_var(--ease-out)]"
	>
		<span
			class="cut-end flex min-h-17 shrink-0 items-center gap-2.5 bg-ink pr-18 pl-4 text-ground [--cut:4.25rem] max-md:pr-16 md:pl-8"
		>
			<span class="sign figures text-4xl leading-none">{needs.count}</span>
			<span class="sign text-lg leading-none">{needs.count === 1 ? 'needs' : 'need'}<br />you</span>
		</span>
		<span class="min-w-0 flex-1 self-center py-1.5 md:-ml-3">
			<span class="line-clamp-2 leading-tight font-semibold max-md:text-[0.9375rem] md:line-clamp-1 md:text-lg">
				<span class="max-md:hidden">{headline(group)}</span><span class="md:hidden">{shortHeadline(group)}</span>
			</span>
			{#if incident}<span class="line-clamp-1 text-sm">
					#{incident.number}
					{incident.title}{#if elsewhere}, and {plural(elsewhere, 'other incident')}{/if}
				</span>{/if}
		</span>
		<span class="flex shrink-0 items-center gap-2 px-4 font-semibold md:pr-8">
			<span class="max-md:sr-only">Review</span>
			<ArrowRight class="size-5 transition-transform group-hover:translate-x-1" />
		</span>
	</button>
{/if}
