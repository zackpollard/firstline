<!--
  Rows of the same thing. Narrow places, such as phones, get a list instead: the first column becomes
  the heading of each entry and the others follow with their labels.

      <Table rows={runners} key={(r) => r.id} label="Runners" columns={[
        { label: 'Name', cell: name, sort: (r) => r.name },
        { label: 'Last seen', cell: seen, sort: (r) => r.lastSeenAt ?? '' }
      ]} />

  With `group`, rows that share one get a heading above them. They're sorted within it.
-->
<script lang="ts" module>
	import type { Snippet } from 'svelte';

	export interface Column<T> {
		label: string;
		cell: Snippet<[T]>;
		/** Makes the heading a button that sorts by this. */
		sort?: (row: T) => string | number;
		/** `end` for numbers. */
		align?: 'start' | 'end';
		/** `label` hides the label in the list, where the value speaks for itself. `all` leaves the column out there. */
		narrow?: 'label' | 'all';
		class?: string;
	}
</script>

<script lang="ts" generics="T">
	import ArrowDown from '@lucide/svelte/icons/arrow-down';
	import ArrowUp from '@lucide/svelte/icons/arrow-up';

	interface Props {
		rows: readonly T[];
		key: (row: T) => string;
		columns: readonly (Column<T> | false | undefined)[];
		/** Names the table for screen readers. */
		label: string;
		/** A menu or button at the end of each row. */
		actions?: Snippet<[T]>;
		/** Dims rows that are off, revoked or muted. */
		dimmed?: (row: T) => boolean;
		/** The heading that a row goes under. They come in the order of the rows. */
		group?: (row: T) => string;
	}
	let { rows, key, columns, label, actions, dimmed, group }: Props = $props();

	const shown = $derived(columns.filter((c): c is Column<T> => !!c));
	let sortedBy = $state<string>();
	let descending = $state(false);

	const groups = $derived(
		group
			? [...Map.groupBy(rows, group)].map(([title, list]) => ({ title, rows: sorted(list) }))
			: [{ title: '', rows: sorted(rows) }]
	);

	function sorted(rows: readonly T[]): readonly T[] {
		const by = shown.find((c) => c.label === sortedBy)?.sort;
		if (!by) return rows;
		const direction = descending ? -1 : 1;
		return rows.toSorted((a, b) => {
			const [x, y] = [by(a), by(b)];
			const order =
				typeof x === 'number' && typeof y === 'number' ? x - y : String(x).localeCompare(String(y), undefined, { numeric: true });
			return order * direction;
		});
	}

	function sortBy(column: Column<T>) {
		if (sortedBy === column.label) descending = !descending;
		else [sortedBy, descending] = [column.label, false];
	}
</script>

<!-- The roles repeat what the elements mean, because changing their display makes some browsers forget it. -->
<!-- svelte-ignore a11y_no_redundant_roles -->
<div class="@container">
	<table role="table" aria-label={label} class="w-full border-collapse text-left @max-xl:block">
		<thead role="rowgroup" class="@max-xl:hidden">
			<tr role="row" class="border-b border-line-strong">
				{#each shown as column (column.label)}
					<th
						role="columnheader"
						scope="col"
						aria-sort={sortedBy === column.label ? (descending ? 'descending' : 'ascending') : undefined}
						class={[
							'py-2 pr-4 text-sm font-semibold whitespace-nowrap text-ink-2 last:pr-0',
							column.align === 'end' && 'text-right'
						]}
					>
						{#if column.sort}
							<button type="button" class="inline-flex items-center gap-1 hover:text-ink" onclick={() => sortBy(column)}>
								{column.label}
								{#if sortedBy === column.label}
									{#if descending}<ArrowDown class="size-3.5" />{:else}<ArrowUp class="size-3.5" />{/if}
								{/if}
							</button>
						{:else}{column.label}{/if}
					</th>
				{/each}
				{#if actions}<th role="columnheader" scope="col" class="w-0"><span class="sr-only">Actions</span></th>{/if}
			</tr>
		</thead>
		{#each groups as { title, rows } (title)}
			<tbody role="rowgroup" class="@max-xl:block">
				{#if title}
					<tr role="row" class="border-b border-line-strong @max-xl:block">
						<th
							role="rowheader"
							scope="rowgroup"
							colspan={shown.length + (actions ? 1 : 0)}
							class="sign pt-7 pb-1.5 text-left text-lg @max-xl:block"
						>
							{title} <span class="figures ml-1 text-ink-3">{rows.length}</span>
						</th>
					</tr>
				{/if}
				{#each rows as row (key(row))}
					<tr
						role="row"
						class={[
							'border-b border-line align-baseline hover:bg-hover/60 @max-xl:relative @max-xl:block @max-xl:py-3.5',
							actions && '@max-xl:pr-12',
							dimmed?.(row) && 'text-ink-3'
						]}
					>
						{#each shown as column, i (column.label)}
							<td
								role="cell"
								class={[
									'py-2.5 pr-4 last:pr-0 @max-xl:block @max-xl:p-0',
									column.align === 'end' && 'figures text-right @max-xl:text-left',
									i === 0 && '@max-xl:mb-1 @max-xl:font-semibold',
									i > 0 && '@max-xl:mt-0.5 @max-xl:flex @max-xl:gap-3',
									column.narrow === 'all' && '@max-xl:hidden',
									column.class
								]}
							>
								<!-- The headings are gone here, so this label is all that screen readers have too. -->
								{#if i > 0}
									<span
										class={[
											'hidden w-28 shrink-0 text-sm leading-[1.7] text-ink-2 @max-xl:inline',
											column.narrow === 'label' && '@max-xl:sr-only'
										]}
									>
										{column.label}
									</span>
								{/if}
								<div class="contents @max-xl:block @max-xl:min-w-0">{@render column.cell(row)}</div>
							</td>
						{/each}
						{#if actions}
							<td
								role="cell"
								class="w-0 py-0.5 text-right align-top whitespace-nowrap @max-xl:absolute @max-xl:top-1 @max-xl:right-0 @max-xl:block @max-xl:w-auto @max-xl:p-0"
							>
								{@render actions(row)}
							</td>
						{/if}
					</tr>
				{/each}
			</tbody>
		{/each}
	</table>
</div>
