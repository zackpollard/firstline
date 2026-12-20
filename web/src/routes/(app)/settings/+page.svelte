<script lang="ts">
	import { shared } from '#lib/data/index.ts';
	import AdminsOnly from '#lib/people/AdminsOnly.svelte';
	import { Loadable, PageTitle } from '#lib/ui/index.ts';
	import StatusPageForm from './StatusPageForm.svelte';
</script>

<PageTitle title="Status page · Settings" />
<AdminsOnly />
<Loadable from={shared.settings}>
	{#snippet children(settings)}<StatusPageForm settings={settings.statusPage} />{/snippet}
</Loadable>
