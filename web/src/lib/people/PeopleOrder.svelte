<!-- People in an order that matters: who takes the first turn, who the next. Put it in a `<Field group>`. -->
<script lang="ts">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';
	import X from '@lucide/svelte/icons/x';
	import { tick } from 'svelte';
	import { names, shared } from '#lib/data/index.ts';
	import { IconButton, Person, Select } from '#lib/ui/index.ts';
	import { moved } from './rules.ts';

	let { value = $bindable() }: { value: string[] } = $props();

	// The select goes back to its first option once someone is added.
	let picked = $state('');
	async function add(id: string) {
		picked = id;
		if (!id) return;
		value = [...value, id];
		await tick();
		picked = '';
	}

	const others = $derived((shared.users.data ?? []).filter((u) => !u.disabled && !value.includes(u.id)));
	const choices = $derived([
		{ value: '', label: value.length ? 'Add another person' : 'Add a person' },
		...others.map((u) => ({ value: u.id, label: u.name }))
	]);
</script>

{#if value.length}
	<ol class="mb-2 divide-y divide-line border-y border-line">
		{#each value as id, i (id)}
			<li class="flex items-center gap-2 py-1">
				<span class="sign figures w-6 shrink-0 text-lg text-ink-3">{i + 1}</span>
				<span class="min-w-0 flex-1 truncate"><Person {id} /></span>
				<IconButton
					size="small"
					icon={ArrowUp}
					label="Move {names.user(id)} up"
					disabled={i === 0}
					onclick={() => void (value = moved(value, i, -1))}
				/>
				<IconButton
					size="small"
					icon={ArrowDown}
					label="Move {names.user(id)} down"
					disabled={i === value.length - 1}
					onclick={() => void (value = moved(value, i, 1))}
				/>
				<IconButton
					size="small"
					icon={X}
					label="Remove {names.user(id)}"
					onclick={() => void (value = value.filter((other) => other !== id))}
				/>
			</li>
		{/each}
	</ol>
{/if}
{#if others.length}
	<Select id={undefined} label="Add a person" options={choices} bind:value={() => picked, (id) => void add(id)} />
{/if}
