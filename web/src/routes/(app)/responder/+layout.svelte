<!-- The heading and tabs of every page in this section. Pages set their own tab title with PageTitle. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { LinkTabs, SectionHeader } from '#lib/ui/index.ts';

	let { children } = $props();
	const tabs = [
		{ href: resolve('responder'), label: 'Setup' },
		{ href: resolve('responder/policy'), label: 'Policy' },
		{ href: resolve('responder/runners'), label: 'Runners' },
		{ href: resolve('responder/tools'), label: 'Connected tools' },
		{ href: resolve('responder/activity'), label: 'Activity' }
	] as const;
</script>

<SectionHeader title="Responder" lede="The AI agent that takes every incident first." tabbed />
<LinkTabs label="Responder" {tabs} />
<div class="pt-6">{@render children()}</div>
