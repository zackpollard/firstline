<!-- What's open beside the list of monitors or a monitor's page: its form, how a job reports in, or its config file. -->
<script lang="ts">
	import type { Monitor } from '#lib/api/index.ts';
	import { Sheet } from '#lib/ui/index.ts';
	import type { MonitorActions } from './actions.svelte.ts';
	import ConfigText from './ConfigText.svelte';
	import HeartbeatSetup from './HeartbeatSetup.svelte';
	import MonitorForm from './MonitorForm.svelte';

	let { actions, monitors }: { actions: MonitorActions; monitors: readonly Monitor[] } = $props();
	const setupMonitor = $derived(monitors.find((m) => m.id === actions.setup?.id));
</script>

<Sheet
	bind:open={() => !!actions.editing, (open) => !open && (actions.editing = undefined)}
	title="Edit {actions.editing?.name ?? ''}"
>
	{#if actions.editing}
		<MonitorForm
			monitor={actions.editing}
			ondone={() => {
				actions.editing = undefined;
				void actions.reload();
			}}
			oncancel={() => (actions.editing = undefined)}
		/>
	{/if}
</Sheet>
<Sheet
	bind:open={() => !!setupMonitor, (open) => !open && (actions.setup = undefined)}
	title="{setupMonitor?.name ?? ''}: how it reports in"
	size="wide"
>
	{#if setupMonitor}
		<HeartbeatSetup
			monitor={setupMonitor}
			url={actions.setup?.url}
			before={actions.setup?.before}
			refresh={actions.reload}
			onreplace={() => actions.replaceAddress(setupMonitor)}
			onclose={() => (actions.setup = undefined)}
		/>
	{/if}
</Sheet>
<Sheet
	bind:open={() => !!actions.text, (open) => !open && (actions.text = undefined)}
	title={actions.text?.title ?? ''}
	size="wide"
>
	{#if actions.text}<ConfigText ids={actions.text.ids} />{/if}
</Sheet>
