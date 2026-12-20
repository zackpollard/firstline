<script lang="ts">
	import { shared } from '#lib/data/index.ts';
	import SettingsLocked from '#lib/people/SettingsLocked.svelte';
	import { Loadable, PageTitle } from '#lib/ui/index.ts';
	import RetentionForm from './RetentionForm.svelte';
</script>

<PageTitle title="Retention · Settings" />
<div class="max-w-2xl">
	<SettingsLocked section="retention" />
	<Loadable from={shared.settings}>
		{#snippet children(settings)}<RetentionForm settings={settings.retention} />{/snippet}
	</Loadable>
</div>
