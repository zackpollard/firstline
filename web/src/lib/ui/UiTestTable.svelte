<!-- Only for ui.test.ts. -->
<script lang="ts">
	import Table from './Table.svelte';

	type Row = { name: string; size: number };
	let { rows, group }: { rows: Row[]; group?: (row: Row) => string } = $props();
</script>

{#snippet name(row: Row)}{row.name}{/snippet}
{#snippet size(row: Row)}{row.size}{/snippet}

<Table
	label="Datasets"
	{rows}
	key={(row) => row.name}
	{...group && { group }}
	columns={[
		{ label: 'Name', cell: name, sort: (row) => row.name },
		{ label: 'Size', cell: size, sort: (row) => row.size, align: 'end' }
	]}
/>
