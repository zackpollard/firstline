<script lang="ts">
	import { resolve } from '$app/paths';
	import type { IncidentRef } from '#lib/api/index.ts';

	let { into }: { into: IncidentRef } = $props();
</script>

<a class="link" href={resolve(`incidents/${into.number}`)}>Merged into #{into.number}</a>
