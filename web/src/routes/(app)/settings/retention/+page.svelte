<script lang="ts">
	import { shared } from '#lib/data/index.ts';
	import AdminsOnly from '#lib/people/AdminsOnly.svelte';
	import { Loadable, PageTitle } from '#lib/ui/index.ts';
	import RetentionForm from './RetentionForm.svelte';
</script>

<PageTitle title="Retention · Settings" />
<div class="max-w-2xl">
	<AdminsOnly />
	<Loadable from={shared.settings}>
		{#snippet children(settings)}<RetentionForm settings={settings.retention} />{/snippet}
	</Loadable>
</div>
