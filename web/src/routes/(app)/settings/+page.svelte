<script lang="ts">
	import { shared } from '#lib/data/index.ts';
	import SettingsLocked from '#lib/people/SettingsLocked.svelte';
	import { Loadable, PageTitle } from '#lib/ui/index.ts';
	import StatusPageForm from './StatusPageForm.svelte';
</script>

<PageTitle title="Status page · Settings" />
<SettingsLocked section="statusPage" />
<Loadable from={shared.settings}>
	{#snippet children(settings)}<StatusPageForm settings={settings.statusPage} />{/snippet}
</Loadable>
