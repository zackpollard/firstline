<!-- The navigation on wide screens. -->
<script lang="ts">
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import { needs } from '#lib/needs/needs.svelte.ts';
	import { session } from '#lib/session.svelte.ts';
	import Glyph from '#lib/ui/Glyph.svelte';
	import { plural } from '#lib/format.ts';
	import { navCount } from './counts.ts';
	import Mark from './Mark.svelte';
	import { isCurrent, nav } from './nav.ts';
	import UserMenu from './UserMenu.svelte';
</script>

<header class="sticky top-0 flex h-dvh w-60 shrink-0 flex-col overflow-y-auto border-r border-line pt-5 pb-3 max-md:hidden">
	<a href={resolve('')} class="mx-5 flex items-center gap-2.5 rounded-sm" aria-label="Firstline, overview">
		<Mark class="size-7" /><span class="sign text-2xl leading-none">Firstline</span>
	</a>

	<nav aria-label="Main" class="mt-7 pr-3">
		<ul class="space-y-px">
			{#each nav as item (item.id)}
				{const current = $derived(isCurrent(item, page.url.pathname))}
				{const counted = $derived(navCount(item.id))}
				<li>
					<a
						href={item.href}
						aria-current={current ? 'page' : undefined}
						class={[
							'flex min-h-9 items-center gap-3 py-1 pr-5 pl-5 font-medium [--cut:2.25rem]',
							current ? 'cut-end bg-ink text-ground' : 'text-ink hover:bg-hover'
						]}
					>
						<item.icon class="size-[1.15rem] shrink-0" />
						<span class="flex-1">{item.label}</span>
						{#if counted}
							<span class={['figures text-sm', current ? 'mr-4' : 'text-ink-2']} title={counted.says}>
								{counted.count}<span class="sr-only">{counted.says}</span>
							</span>
						{/if}
					</a>
				</li>
			{/each}
		</ul>
	</nav>

	<div class="mt-auto px-2 pt-6">
		{#if !needs.sure && needs.total === 0}
			<!-- ConnectionNotice says what's wrong; it would be a lie to say that nothing is waiting. -->
		{:else if needs.total === 0}
			<p class="flex items-center gap-2 px-3 py-2 text-ink-2"><Glyph shape="ok" class="text-ok" />Nothing needs you</p>
		{:else if needs.count === 0}
			<button
				type="button"
				class="w-full rounded-md px-3 py-2 text-left text-ink-2 hover:bg-hover"
				onclick={() => (needs.open = true)}
			>
				{plural(needs.total, 'thing')} waiting for a responder
			</button>
		{/if}
		{#if session.me.statusUrl}
			<a
				href={session.me.statusUrl}
				target="_blank"
				rel="noopener"
				class="flex min-h-9 items-center gap-2 rounded-md px-3 text-ink-2 hover:bg-hover hover:text-ink"
			>
				<ExternalLink class="size-4" />Public status page
			</a>
		{/if}
		<div class="mt-2 border-t border-line pt-2"><UserMenu /></div>
	</div>
</header>
