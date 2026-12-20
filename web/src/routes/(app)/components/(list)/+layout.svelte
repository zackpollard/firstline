<!-- The two ways to look at all components: as the status page groups them, and by what needs what. -->
<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { session } from '#lib/session.svelte.ts';
	import { Button, Dialog, LinkTabs, SectionHeader, Sheet } from '#lib/ui/index.ts';
	import ComponentForm from '../ComponentForm.svelte';
	import GroupForm from '../GroupForm.svelte';

	let { children } = $props();
	let adding = $state<'component' | 'group'>();
	const tabs = [
		{ href: resolve('components'), label: 'By group' },
		{ href: resolve('components/dependencies'), label: 'What needs what' }
	] as const;
</script>

{#snippet actions()}
	{#if session.can('admin')}
		<Button onclick={() => void (adding = 'group')}>Add a group</Button>
		<Button look="primary" icon={Plus} onclick={() => void (adding = 'component')}>Add a component</Button>
	{/if}
{/snippet}

<SectionHeader title="Components" lede="Everything you'd miss if it stopped, and the hosts it runs on." tabbed {actions} />
<LinkTabs label="Components" {tabs} />
<div class="pt-6">{@render children()}</div>

<Sheet
	bind:open={() => adding === 'component', (open) => (adding = open ? 'component' : undefined)}
	title="Add a component"
	description="Something people use, or a host or service that others need."
>
	<ComponentForm ondone={(made) => goto(resolve(`components/${made.id}`))} oncancel={() => (adding = undefined)} />
</Sheet>
<Dialog bind:open={() => adding === 'group', (open) => (adding = open ? 'group' : undefined)} title="Add a group">
	<GroupForm ondone={() => (adding = undefined)} />
</Dialog>
