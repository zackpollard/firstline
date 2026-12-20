<!-- A number and a unit for settings that the API keeps in seconds. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { controlStyle, currentField } from './form.svelte.ts';
	import Select from './Select.svelte';

	const units = [
		{ value: 1, label: 'seconds' },
		{ value: 60, label: 'minutes' },
		{ value: 3600, label: 'hours' },
		{ value: 86_400, label: 'days' }
	];

	interface Props {
		/** In seconds. Null while it's empty. */
		value: number | null | undefined;
		/** The units to offer, in seconds. */
		in?: number[];
		placeholder?: string;
	}
	let { value = $bindable(), in: offered = [1, 60, 3600], placeholder }: Props = $props();
	const field = currentField();

	const choices = $derived(units.filter((u) => offered.includes(u.value)));
	/** The largest unit that needs no fraction. */
	const fitting = () => choices.findLast((u) => value && value % u.value === 0)?.value ?? choices[0]!.value;
	let unit = $state(untrack(fitting));
	// What was typed keeps its unit. A value that came from elsewhere, such as another kind's default, gets its own.
	let typed = untrack(() => value);
	$effect.pre(() => {
		if (value === typed && choices.some((u) => u.value === unit)) return;
		typed = value;
		unit = fitting();
	});
	function set(next: number | null) {
		typed = next;
		value = next;
	}
	const amount = $derived(value === null || value === undefined ? '' : value / unit);
</script>

<div class="flex gap-2">
	<input
		{...field?.attributes}
		type="number"
		min="0"
		step="any"
		inputmode="decimal"
		{placeholder}
		value={amount}
		oninput={(event) => {
			const amount = event.currentTarget.valueAsNumber;
			set(Number.isNaN(amount) ? null : Math.round(amount * unit));
		}}
		class={[controlStyle, 'figures w-24!']}
	/>
	<Select
		label="Unit"
		id={undefined}
		options={choices}
		class="w-36"
		bind:value={
			() => unit,
			(next) => {
				if (value) set(Math.round((value / unit) * next));
				unit = next;
			}
		}
	/>
</div>
