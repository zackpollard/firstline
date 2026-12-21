<!--
  A button, or a link that looks like one when it has `href`.

  If `onclick` returns a promise, the button shows that it's working and ignores more presses until
  the promise settles. An error it throws becomes a toast, so most handlers need no try/catch.
-->
<script lang="ts" module>
	export type ButtonLook = 'primary' | 'plain' | 'quiet' | 'danger' | 'call';

	const looks: Record<ButtonLook, string> = {
		primary: 'bg-ink text-ground hover:bg-ink-2',
		plain: 'bg-surface text-ink border border-line-strong hover:bg-hover',
		quiet: 'text-ink hover:bg-hover',
		danger: 'bg-bad text-on-bad hover:brightness-90',
		call: 'bg-call text-on-call hover:bg-call-hover'
	};
</script>

<script lang="ts">
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import type { Component, Snippet } from 'svelte';
	import type { HTMLAnchorAttributes, HTMLButtonAttributes } from 'svelte/elements';
	import { session, type Role } from '#lib/session.svelte.ts';
	import { toast } from './toast.svelte.ts';

	interface Props extends Omit<HTMLButtonAttributes, 'onclick' | 'disabled' | 'class'> {
		/** `primary` once per view at most. `call` only for what Firstline needs from a person. */
		look?: ButtonLook;
		size?: 'small' | 'normal';
		icon?: Component<{ class?: string }>;
		href?: string;
		target?: HTMLAnchorAttributes['target'];
		onclick?: (event: MouseEvent) => unknown;
		/** Shows it as working. Only needed when something other than `onclick` does the work. */
		busy?: boolean;
		disabled?: boolean;
		/** Why it can't be used now. This also disables it, and is shown on hover and when pressed. */
		blocked?: string | false | undefined;
		/** The role it takes. People without it see it disabled, with the reason. */
		needs?: Role;
		class?: string;
		children?: Snippet;
	}
	let {
		look = 'plain',
		size = 'normal',
		icon: Icon,
		href,
		target,
		onclick,
		busy = false,
		disabled = false,
		blocked,
		needs,
		type = 'button',
		class: classes = '',
		children,
		...rest
	}: Props = $props();

	let running = $state(false);
	const working = $derived(busy || running);
	const reason = $derived(needs && !session.can(needs) ? `This needs the ${needs} role` : blocked || undefined);

	// Reasons have to be reachable by keyboard, so a button with one stays focusable.
	const off = $derived(disabled || reason !== undefined);

	async function press(event: MouseEvent) {
		if (off || working) {
			event.preventDefault();
			if (reason) toast.error(`${reason}.`); // The tooltip says so too, but touch screens have none.
			return;
		}
		const result = onclick?.(event);
		if (!(result instanceof Promise)) return;
		running = true;
		try {
			await result;
		} catch (error) {
			toast.error(error);
		} finally {
			running = false;
		}
	}

	const style = $derived([
		'relative inline-flex shrink-0 items-center justify-center gap-2 rounded-md font-semibold whitespace-nowrap select-none',
		'transition-[background-color,filter] duration-100 active:translate-y-px',
		size === 'small' ? 'min-h-8 px-2.5 text-sm pointer-coarse:min-h-10' : 'min-h-9.5 px-3.5 pointer-coarse:min-h-11',
		looks[look],
		off && 'cursor-not-allowed opacity-50 active:translate-y-0',
		classes
	]);
</script>

{#snippet content()}
	{#if working}
		<LoaderCircle class="size-[1.15em] motion-safe:animate-spin" />
	{:else if Icon}
		<Icon class="size-[1.15em]" />
	{/if}
	<!-- No space after what's in it. When that ends in hidden text, the space counts as one more item and takes a gap. -->
	{@render children?.()}{#if reason}<span class="sr-only">{' '}({reason})</span>{/if}
{/snippet}

{#if href && !off}
	<a
		{href}
		{target}
		rel={target === '_blank' ? 'noopener noreferrer' : undefined}
		class={style}
		onclick={press}
		title={rest.title}
		aria-label={rest['aria-label']}
	>
		{@render content()}
	</a>
{:else}
	<button
		{type}
		{...rest}
		class={style}
		disabled={disabled && !reason}
		aria-disabled={off || working}
		aria-busy={working}
		title={reason ?? rest.title}
		onclick={press}
	>
		{@render content()}
	</button>
{/if}
