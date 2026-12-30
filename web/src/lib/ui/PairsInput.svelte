<!-- Names and values, such as labels, headers and argument patterns. Put it in a `<Field group>`. -->
<script lang="ts">
	import Plus from '@lucide/svelte/icons/plus';
	import X from '@lucide/svelte/icons/x';
	import { untrack } from 'svelte';
	import Button from './Button.svelte';
	import IconButton from './IconButton.svelte';
	import Input from './Input.svelte';
	import PasswordInput from './PasswordInput.svelte';
	import { provideField } from './form.svelte.ts';

	interface Props {
		value: Record<string, string>;
		/** What the two columns hold: "Argument" and "Pattern". */
		names: [string, string];
		/** Hides the values, for headers that hold credentials. */
		secret?: boolean;
		/** Names that are on more than one row. A form refuses them: the last row would win silently. */
		twice?: string[];
		/** Whether a row has a value and no name. Nothing of it is in `value`, so a form can refuse it. */
		nameless?: boolean;
	}
	let {
		value = $bindable(),
		names,
		secret = false,
		twice = $bindable<string[]>([]),
		nameless = $bindable(false)
	}: Props = $props();

	// Rows are kept apart from `value`, which can't hold the half-typed ones.
	let rows = $state(untrack(() => Object.entries(value).map(([name, text]) => ({ name, text }))));
	provideField(undefined);

	/** Names on more than one row. */
	const repeated = () => [
		...new Set(rows.map((row) => row.name.trim()).filter((name, i, all) => name && all.indexOf(name) !== i))
	];

	function changed() {
		value = Object.fromEntries(rows.flatMap((row) => (row.name.trim() ? [[row.name.trim(), row.text]] : [])));
		// Set synchronously, so a form that saves or tries right after a keystroke sees them.
		twice = repeated();
		nameless = rows.some((row) => !row.name.trim() && !!row.text.trim());
	}

	// Once on mount, so a form that bound `twice` starts from what the rows hold.
	$effect(() => {
		twice = repeated();
	});
</script>

<div class="flex flex-col gap-2">
	{#each rows as row, i (row)}
		<div class="flex gap-2">
			<Input
				mono
				aria-label="{names[0]} {i + 1}"
				placeholder={names[0]}
				bind:value={() => row.name, (next) => ((row.name = String(next ?? '')), changed())}
				class="flex-1"
			/>
			<div class="flex-[1.6]">
				{#if secret}
					<PasswordInput
						autocomplete="off"
						aria-label="{names[1]} {i + 1}"
						placeholder={names[1]}
						bind:value={() => row.text, (next) => ((row.text = next), changed())}
					/>
				{:else}
					<Input
						mono
						aria-label="{names[1]} {i + 1}"
						placeholder={names[1]}
						bind:value={() => row.text, (next) => ((row.text = String(next ?? '')), changed())}
					/>
				{/if}
			</div>
			<IconButton
				icon={X}
				label="Remove {row.name || `row ${i + 1}`}"
				onclick={() => {
					rows.splice(i, 1);
					changed();
				}}
			/>
		</div>
	{/each}
	<div>
		<Button size="small" icon={Plus} onclick={() => void rows.push({ name: '', text: '' })}>Add {names[0].toLowerCase()}</Button>
	</div>
</div>
