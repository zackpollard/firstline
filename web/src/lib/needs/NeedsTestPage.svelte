<!-- Only for needs.test.ts. -->
<script lang="ts">
	import PageTitle from '#lib/ui/PageTitle.svelte';
	import ConnectionNotice from '#lib/shell/ConnectionNotice.svelte';
	import NeedsSheet from './NeedsSheet.svelte';
	import NeedsStrip from './NeedsStrip.svelte';
</script>

<PageTitle title="Overview" />
<NeedsStrip />
<ConnectionNotice />
<NeedsSheet />
