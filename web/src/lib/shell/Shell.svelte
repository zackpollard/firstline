<!-- Everything around a page once someone is signed in. -->
<script lang="ts">
	import type { Snippet } from 'svelte';
	import { afterNavigate } from '$app/navigation';
	import { resolve } from '$app/paths';
	import NeedsSheet from '#lib/needs/NeedsSheet.svelte';
	import NeedsStrip from '#lib/needs/NeedsStrip.svelte';
	import { needs } from '#lib/needs/needs.svelte.ts';
	import BottomBar from './BottomBar.svelte';
	import ConnectionNotice from './ConnectionNotice.svelte';
	import Mark from './Mark.svelte';
	import Rail from './Rail.svelte';
	import SignInNotice from './SignInNotice.svelte';

	let { children }: { children: Snippet } = $props();
	let main = $state<HTMLElement>();

	// A new page starts at its heading, for people who can't see that the page changed. Between the
	// tabs of a section the heading stays the same, so there focus stays on the tab.
	let heading: HTMLElement | null | undefined;
	afterNavigate(({ from, to, type, shallow }) => {
		const before = heading;
		heading = main?.querySelector('h1');
		if (type === 'enter' || shallow || from?.url.pathname === to?.url.pathname) return;
		const tab = heading === before ? main?.querySelector<HTMLElement>('nav [aria-current="page"]') : null;
		(tab ?? heading ?? main)?.focus({ preventScroll: true });
	});
</script>

<a
	href="#main"
	class="sr-only z-50 rounded-md bg-ink px-4 py-2 font-semibold text-ground focus:not-sr-only focus:fixed focus:top-3 focus:left-3"
>
	Skip to the page
</a>

<div class="flex min-h-dvh">
	<Rail />
	<div class="flex min-w-0 flex-1 flex-col">
		<header
			class="flex items-center gap-2.5 border-b border-line px-4 pt-[calc(0.75rem+env(safe-area-inset-top))] pb-3 md:hidden"
		>
			<a href={resolve('')} class="flex items-center gap-2 rounded-sm" aria-label="Firstline, overview">
				<Mark class="size-6" /><span class="sign text-xl leading-none">Firstline</span>
			</a>
		</header>
		<NeedsStrip />
		<ConnectionNotice />
		<SignInNotice />
		<main
			id="main"
			bind:this={main}
			tabindex="-1"
			class={[
				'w-full max-w-[84rem] flex-1 px-4 pt-6 md:px-8 md:pt-8 md:pb-16',
				needs.count ? 'max-md:pb-[calc(var(--bottom-bar)+7rem)]' : 'max-md:pb-[calc(var(--bottom-bar)+2rem)]'
			]}
		>
			{@render children()}
		</main>
	</div>
</div>
<BottomBar />
<NeedsSheet />
