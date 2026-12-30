<!-- A file from this device, in a `Field`. -->
<script lang="ts">
	import { controlStyle, currentField } from '#lib/ui/form.svelte.ts';

	let { onpick, accept }: { onpick: (file: File | undefined) => void; accept: string } = $props();
	const field = currentField();
</script>

<input
	type="file"
	{accept}
	{...field?.attributes}
	onchange={(event) => onpick(event.currentTarget.files?.[0])}
	class={[
		controlStyle,
		'cursor-pointer bg-surface! pl-1.5! file:mr-3 file:my-1 file:cursor-pointer file:rounded-sm file:border-0 file:bg-sunken file:px-3 file:py-1 file:font-semibold file:text-ink'
	]}
/>
