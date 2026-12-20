<!--
  A short list where the differences between the options matter, with a line of help for each. Put it
  in a `<Field group>`. `options('mode')` from words.ts gives the options for an enum.
-->
<script lang="ts" generics="V extends string | number | boolean">
	interface Props {
		value: V | undefined;
		options: readonly { value: V; label: string; help?: string; disabled?: boolean }[];
		onchange?: (value: V) => void;
	}
	let { value = $bindable(), options, onchange }: Props = $props();
	const id = $props.id();
</script>

<div class="divide-y divide-line border-y border-line">
	{#each options as option, i (option.value)}
		<label
			class={[
				'flex gap-3 py-2.5 pr-2 pl-1',
				option.disabled ? 'cursor-not-allowed opacity-50' : 'has-checked:bg-hover hover:bg-hover'
			]}
		>
			<input
				type="radio"
				name={id}
				value={option.value}
				disabled={option.disabled}
				bind:group={value}
				onchange={() => onchange?.(option.value)}
				aria-describedby={option.help ? `${id}-${i}` : undefined}
				class="mt-[0.2em] size-[1.15rem] shrink-0 accent-ink"
			/>
			<span class="min-w-0">
				<span class="block font-semibold">{option.label}</span>
				{#if option.help}<span id="{id}-{i}" class="block text-sm text-ink-2">{option.help}</span>{/if}
			</span>
		</label>
	{/each}
</div>
