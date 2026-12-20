<!-- The heading and tabs of every page in this section. Pages set their own tab title with PageTitle. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { LinkTabs, SectionHeader } from '#lib/ui/index.ts';

	let { children } = $props();
	const tabs = [
		{ href: resolve('signals'), label: 'Sources' },
		{ href: resolve('signals/checks'), label: 'Checks' },
		{ href: resolve('signals/rules'), label: 'Rules' },
		{ href: resolve('signals/monitors'), label: 'Monitors' },
		{ href: resolve('signals/changes'), label: 'Changes' }
	] as const;
</script>

<SectionHeader title="Signals" lede="Where Firstline hears about trouble, and what each check counts towards." tabbed />
<LinkTabs label="Signals" {tabs} />
<div class="pt-6">{@render children()}</div>
