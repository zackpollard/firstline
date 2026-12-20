<!-- The heading and tabs of every page in this section. Pages set their own tab title with PageTitle. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import { LinkTabs, SectionHeader } from '#lib/ui/index.ts';

	let { children } = $props();
	const tabs = [
		{ href: resolve('on-call'), label: 'Right now' },
		{ href: resolve('on-call/rotas'), label: 'Rotas' },
		{ href: resolve('on-call/escalation'), label: 'Escalation' },
		{ href: resolve('on-call/channels'), label: 'Channels' }
	] as const;
</script>

<SectionHeader title="On call" lede="Who gets paged, when, and what happens if nobody answers." tabbed />
<LinkTabs label="On call" {tabs} />
<div class="pt-6">{@render children()}</div>
