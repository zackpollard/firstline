<script lang="ts" module>
	/** This browser's time zone, the best guess for a new person or rota. */
	export const localTimezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
	const known = Intl.supportedValuesOf('timeZone');
</script>

<script lang="ts">
	import Select from './Select.svelte';

	let { value = $bindable() }: { value: string } = $props();

	// A stored zone may be an alias this browser doesn't list, so it's always offered.
	const options = $derived(
		[...new Set(['UTC', localTimezone, value, ...known])]
			.filter(Boolean)
			.map((zone) => ({ value: zone, label: zone.replaceAll('_', ' ') }))
	);
</script>

<Select bind:value {options} autocomplete="off" />
