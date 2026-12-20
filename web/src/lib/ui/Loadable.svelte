<!--
  Shows a resource in whichever state it's in: loading, failed, or here. After a failed reload it
  keeps the old data and says that it's old.

      <Loadable from={rotas}>
        {#snippet children(list)}…{/snippet}
      </Loadable>
-->
<script lang="ts" generics="T">
	import type { Snippet } from 'svelte';
	import type { ApiError } from '#lib/api/index.ts';
	import Button from './Button.svelte';
	import Notice from './Notice.svelte';
	import Problem from './Problem.svelte';
	import Skeleton from './Skeleton.svelte';

	interface Props {
		from: { readonly data: T | undefined; readonly error: ApiError | undefined; refresh: () => Promise<void> };
		/** How many placeholder rows to show while loading. */
		rows?: number;
		/** Replaces the placeholder rows. */
		loading?: Snippet;
		children: Snippet<[T]>;
	}
	let { from, rows = 5, loading, children }: Props = $props();
</script>

{#if from.data !== undefined}
	{#if from.error}
		<Notice tone="warn" class="mb-5">
			This may be out of date. {from.error.message}
			{#snippet actions()}<Button size="small" onclick={() => from.refresh()}>Try again</Button>{/snippet}
		</Notice>
	{/if}
	{@render children(from.data)}
{:else if from.error}
	<Problem error={from.error} retry={() => from.refresh()} />
{:else if loading}
	{@render loading()}
{:else}
	<Skeleton {rows} />
{/if}
