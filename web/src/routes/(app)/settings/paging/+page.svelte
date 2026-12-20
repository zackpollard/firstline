<script lang="ts">
	import { shared } from '#lib/data/index.ts';
	import AdminsOnly from '#lib/people/AdminsOnly.svelte';
	import { Loadable, PageTitle } from '#lib/ui/index.ts';
	import PagingForm from './PagingForm.svelte';
</script>

<PageTitle title="Paging · Settings" />
<div class="max-w-2xl">
	<AdminsOnly />
	<Loadable from={shared.settings}>
		{#snippet children(settings)}<PagingForm settings={settings.paging} />{/snippet}
	</Loadable>
</div>
