<script lang="ts">
	import { shared } from '#lib/data/index.ts';
	import SettingsLocked from '#lib/people/SettingsLocked.svelte';
	import { Loadable, PageTitle } from '#lib/ui/index.ts';
	import DetectionForm from './DetectionForm.svelte';
</script>

<PageTitle title="Detection · Settings" />
<div class="max-w-2xl">
	<SettingsLocked section="correlation" />
	<Loadable from={shared.settings}>
		{#snippet children(settings)}<DetectionForm settings={settings.correlation} />{/snippet}
	</Loadable>
</div>
