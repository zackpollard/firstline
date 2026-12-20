<!--
  A menu of actions, behind a "more" button unless `trigger` says otherwise.

      <Menu label="More for {rota.name}" items={[
        { label: 'Edit', icon: Pencil, run: () => (editing = true) },
        { label: 'Delete', icon: Trash2, danger: true, needs: 'admin', run: remove }
      ]} />
-->
<script lang="ts" module>
	import type { Component } from 'svelte';
	import type { Role } from '#lib/session.svelte.ts';

	export interface MenuItem {
		label: string;
		icon?: Component<{ class?: string }>;
		/** A promise it returns may fail; the error becomes a toast. */
		run?: () => unknown;
		href?: string;
		danger?: boolean;
		/** Leaves the item out for people without the role. */
		needs?: Role;
		/** Why it can't be used now. */
		blocked?: string | false | undefined;
		/** Marks the current choice among several. */
		checked?: boolean;
	}
</script>

<script lang="ts">
	import Check from '@lucide/svelte/icons/check';
	import Ellipsis from '@lucide/svelte/icons/ellipsis';
	import { DropdownMenu } from 'bits-ui';
	import type { Snippet } from 'svelte';
	import { session } from '#lib/session.svelte.ts';
	import Button from './Button.svelte';
	import { toast } from './toast.svelte.ts';

	interface Props {
		/** Names the menu, and what it's for: "More for Photos". */
		label: string;
		/** Groups are separated by a line. */
		items: (MenuItem | 'line')[];
		side?: 'top' | 'bottom' | 'right';
		align?: 'start' | 'end';
		/** Spread the props onto a button: `{#snippet trigger(props)}<Button {...props}>Add</Button>{/snippet}` */
		trigger?: Snippet<[Record<string, unknown>]>;
	}
	let { label, items, side = 'bottom', align = 'end', trigger }: Props = $props();

	const allowed = $derived(items.filter((item) => item === 'line' || !item.needs || session.can(item.needs)));

	async function choose(item: MenuItem) {
		try {
			await item.run?.();
		} catch (error) {
			toast.error(error);
		}
	}
	const itemStyle =
		'flex min-h-9 items-center gap-2.5 px-3 py-1.5 outline-none select-none data-highlighted:bg-hover data-disabled:cursor-not-allowed data-disabled:opacity-50 pointer-coarse:min-h-11';
</script>

{#snippet face(item: MenuItem)}
	{#if item.icon}<item.icon class="size-4 shrink-0" />{/if}
	<span class="min-w-0 flex-1">
		{item.label}
		{#if item.blocked}<span class="block text-sm">{item.blocked}</span>{/if}
	</span>
	{#if item.checked}<Check class="size-4 shrink-0" />{/if}
{/snippet}

{#if allowed.length}
	<DropdownMenu.Root>
		<DropdownMenu.Trigger>
			{#snippet child({ props })}
				{#if trigger}
					{@render trigger({ 'aria-label': label, ...props })}
				{:else}
					<Button
						{...props}
						look="quiet"
						aria-label={label}
						title={label}
						icon={Ellipsis}
						class="w-9.5 px-0! pointer-coarse:w-11"
					/>
				{/if}
			{/snippet}
		</DropdownMenu.Trigger>
		<DropdownMenu.Portal>
			<DropdownMenu.Content
				{side}
				{align}
				sideOffset={4}
				collisionPadding={12}
				aria-label={label}
				class="z-50 min-w-48 rounded-md bg-surface py-1 shadow-over outline-none motion-safe:animate-[rise_.12s_var(--ease-out)]"
			>
				{#each allowed as item, i (i)}
					{#if item === 'line'}
						<DropdownMenu.Separator class="my-1 border-t border-line" />
					{:else if item.href && !item.blocked}
						<DropdownMenu.Item>
							{#snippet child({ props })}<a {...props} href={item.href} class={itemStyle}>{@render face(item)}</a>{/snippet}
						</DropdownMenu.Item>
					{:else if item.checked !== undefined}
						<DropdownMenu.CheckboxItem
							checked={item.checked}
							disabled={!!item.blocked}
							onSelect={() => void choose(item)}
							class={itemStyle}
						>
							{@render face(item)}
						</DropdownMenu.CheckboxItem>
					{:else}
						<DropdownMenu.Item
							disabled={!!item.blocked}
							onSelect={() => void choose(item)}
							class={[itemStyle, item.danger && 'text-bad-text']}
						>
							{@render face(item)}
						</DropdownMenu.Item>
					{/if}
				{/each}
			</DropdownMenu.Content>
		</DropdownMenu.Portal>
	</DropdownMenu.Root>
{/if}
