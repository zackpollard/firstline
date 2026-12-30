<!-- The heading and tabs of every page in this section. Pages set their own tab title with PageTitle. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { page } from '$app/state';
	import NeedsRole from '#lib/parts/NeedsRole.svelte';
	import { session } from '#lib/session.svelte.ts';
	import { LinkTabs, PageTitle, SectionHeader } from '#lib/ui/index.ts';

	let { children } = $props();
	const tabs = [
		{ href: resolve('settings'), label: 'Status page' },
		{ href: resolve('settings/detection'), label: 'Detection' },
		{ href: resolve('settings/paging'), label: 'Paging' },
		{ href: resolve('settings/people'), label: 'People' },
		{ href: resolve('settings/tokens'), label: 'API tokens', needs: 'admin' },
		{ href: resolve('settings/secrets'), label: 'Secrets', needs: 'admin' },
		{ href: resolve('settings/plugins'), label: 'Plugins', needs: 'admin' },
		{ href: resolve('settings/subscribers'), label: 'Subscribers', needs: 'admin' },
		{ href: resolve('settings/publishing'), label: 'Publishing', needs: 'admin' },
		{ href: resolve('settings/retention'), label: 'Retention' },
		{ href: resolve('settings/audit'), label: 'Audit log', needs: 'admin' }
	] as const;
	// The API refuses most of what these pages load, so for others they'd be half empty and half wrong.
	const shut = $derived(tabs.find((tab) => tab.href === page.url.pathname && 'needs' in tab && !session.can(tab.needs)));
</script>

<SectionHeader title="Settings" lede="How this install behaves." tabbed />
<div class="lg:grid lg:grid-cols-[11rem_1fr] lg:gap-10">
	<LinkTabs label="Settings" {tabs} upright />
	<div class="min-w-0 max-lg:pt-6">
		{#if shut}
			<PageTitle title="{shut.label} · Settings" />
			<NeedsRole role="admin" what="This page" />
		{:else}{@render children()}{/if}
	</div>
</div>
