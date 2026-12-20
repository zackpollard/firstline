<!-- The pages of one section. Use it in the section's layout, under its heading. -->
<script lang="ts">
	import { page } from '$app/state';
	import { session, type Role } from '#lib/session.svelte.ts';
	import { moreBeside } from './more-beside.ts';
	import { tabStyle } from './tabs.ts';

	interface Props {
		label: string;
		tabs: readonly { href: string; label: string; count?: number | undefined; needs?: Role }[];
		/** A list down the side on wide screens, for sections with many pages. */
		upright?: boolean;
	}
	let { label, tabs, upright = false }: Props = $props();

	const allowed = $derived(tabs.filter((tab) => !tab.needs || session.can(tab.needs)));
	// The longest match wins, so `/signals/checks/chk_1` belongs to Checks and not to Sources. Tabs that are
	// left out count too, so that being on one by its address doesn't mark another.
	const current = $derived(
		tabs
			.filter((tab) => page.url.pathname === tab.href || page.url.pathname.startsWith(`${tab.href}/`))
			.sort((a, b) => b.href.length - a.href.length)[0]
	);

	let list = $state<HTMLElement>();
	$effect(() => {
		if (current) list?.querySelector('[aria-current]')?.scrollIntoView({ block: 'nearest', inline: 'center' });
	});
</script>

<nav
	bind:this={list}
	{@attach moreBeside}
	aria-label={label}
	class={[
		'fade-more flex gap-6 overflow-x-auto border-b border-line [scrollbar-width:none] max-sm:gap-4',
		upright && 'lg:flex-col lg:gap-0 lg:border-b-0 lg:border-l'
	]}
>
	{#each allowed as tab (tab.href)}
		<a
			href={tab.href}
			aria-current={tab === current ? 'page' : undefined}
			class={[tabStyle, upright && 'lg:mb-0 lg:-ml-px lg:border-b-0 lg:border-l-3 lg:py-1.5 lg:pl-4']}
		>
			{tab.label}
			{#if tab.count}<span class="figures font-normal text-ink-2">{tab.count}</span>{/if}
		</a>
	{/each}
</nav>
