<!-- The navigation on phones. "More" holds what doesn't fit. -->
<script lang="ts">
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import MenuIcon from '@lucide/svelte/icons/menu';
	import { afterNavigate } from '$app/navigation';
	import { page } from '$app/state';
	import { needs } from '#lib/needs/needs.svelte.ts';
	import { session } from '#lib/session.svelte.ts';
	import { Dialog } from '#lib/ui/index.ts';
	import { navCount } from './counts.ts';
	import { barItems, isCurrent, nav } from './nav.ts';
	import UserMenu from './UserMenu.svelte';

	let more = $state(false);
	afterNavigate(() => (more = false));

	const inBar = nav.filter((item) => barItems.includes(item.id));
	const inMore = nav.filter((item) => !barItems.includes(item.id));
	const elsewhere = $derived(inMore.some((item) => isCurrent(item, page.url.pathname)));

	const slot = 'relative flex h-16 flex-col items-center justify-center gap-1 text-xs font-medium';
	const mark = 'before:absolute before:inset-x-3 before:top-0 before:h-1 before:bg-ink';
</script>

<nav
	aria-label="Main"
	class="fixed inset-x-0 bottom-0 z-30 border-t border-line-strong bg-ground pb-[env(safe-area-inset-bottom)] md:hidden"
>
	<ul class="grid grid-cols-5">
		{#each inBar as item (item.id)}
			{const current = $derived(isCurrent(item, page.url.pathname))}
			{const counted = $derived(navCount(item.id))}
			<li>
				<a href={item.href} aria-current={current ? 'page' : undefined} class={[slot, current ? mark : 'text-ink-2']}>
					<span class="relative">
						<item.icon class="size-5.5" />
						{#if counted}
							<span
								class="figures absolute -top-1.5 left-4 min-w-4.5 rounded-full bg-ink px-1 text-center text-[0.6875rem] leading-4.5 text-ground"
								aria-hidden="true"
							>
								{counted.count}
							</span>
							<span class="sr-only">{counted.says}</span>
						{/if}
					</span>
					{item.label}
				</a>
			</li>
		{/each}
		<li>
			<button
				type="button"
				class={[slot, 'w-full', elsewhere ? mark : 'text-ink-2']}
				aria-haspopup="dialog"
				aria-expanded={more}
				onclick={() => (more = true)}
			>
				<MenuIcon class="size-5.5" />More
			</button>
		</li>
	</ul>
</nav>

<Dialog bind:open={more} title="More">
	<ul class="-mx-2 -mt-2">
		{#each inMore as item (item.id)}
			{const counted = $derived(navCount(item.id))}
			<li>
				<a
					href={item.href}
					aria-current={isCurrent(item, page.url.pathname) ? 'page' : undefined}
					class="flex min-h-13 items-center gap-4 rounded-md px-2 text-lg aria-[current=page]:font-semibold"
				>
					<item.icon class="size-5.5" />
					<span class="flex-1">{item.label}</span>
					{#if counted}<span class="text-sm text-ink-2">{counted.says}</span>{/if}
				</a>
			</li>
		{/each}
		{#if session.me.statusUrl}
			<li>
				<a
					href={session.me.statusUrl}
					target="_blank"
					rel="noopener"
					class="flex min-h-13 items-center gap-4 rounded-md px-2 text-lg"
				>
					<ExternalLink class="size-5.5" />Public status page
				</a>
			</li>
		{/if}
		{#if needs.total && !needs.count}
			<li>
				<button type="button" class="min-h-13 px-2 text-left text-ink-2" onclick={() => ((more = false), (needs.open = true))}>
					{needs.total} waiting for a responder
				</button>
			</li>
		{/if}
	</ul>
	<div class="-mx-3 mt-3 border-t border-line pt-3"><UserMenu /></div>
</Dialog>
