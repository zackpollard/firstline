<!--
  A form around a `form(...)` state. It shows errors, moves focus to the first field that's wrong,
  and lays its fields out in one column.

      <Form of={rota} submit="Add rota" oncancel={() => (open = false)}>
        <Field name="name" label="Name"><Input bind:value={rota.values.name} /></Field>
      </Form>
-->
<script lang="ts">
	import { tick, untrack, type Snippet } from 'svelte';
	import { beforeNavigate } from '$app/navigation';
	import Button, { type ButtonLook } from './Button.svelte';
	import { provideForm, type FormView } from './form.svelte.ts';
	import Notice from './Notice.svelte';

	interface Props {
		/** Doesn't change while the form is on screen. Use `{#key}` to swap one for another. */
		of: FormView;
		/** What the button does, as a verb and its object: "Add rota". */
		submit: string;
		look?: ButtonLook;
		oncancel?: () => void;
		/** Called after it worked. */
		ondone?: () => void;
		/** Makes everything read-only, with the reason, such as for objects from config files. */
		blocked?: string | false | undefined;
		/** Asks before leaving the page with changes that aren't saved. For long texts and whole pages. */
		guard?: boolean;
		class?: string;
		children: Snippet;
		/** More controls beside the submit button. */
		actions?: Snippet;
	}
	let {
		of,
		submit,
		look = 'primary',
		oncancel,
		ondone,
		blocked,
		guard = false,
		class: classes = '',
		children,
		actions
	}: Props = $props();

	// One mistake with its message beside the field needs no second message down here, and neither do
	// mistakes that were all mended since.
	const wrong = $derived(Object.keys(of.errors));
	const mended = $derived(wrong.length > 0 && !wrong.some((field) => of.problem(field)));
	const summary = $derived(!mended && (of.unplaced.length || wrong.length !== 1) ? of.message : undefined);
	let element = $state<HTMLFormElement>();
	provideForm(untrack(() => of));

	async function send(event: SubmitEvent) {
		event.preventDefault();
		if (blocked) return;
		if (await of.submit()) {
			ondone?.();
			return;
		}
		await tick();
		const first = element?.querySelector<HTMLElement>('[aria-invalid="true"]');
		(first ?? element?.querySelector<HTMLElement>('[data-form-message]'))?.focus();
	}

	beforeNavigate((navigation) => {
		if (guard && of.dirty && !of.busy && !navigation.willUnload && !confirm('Leave without saving? Your changes will be lost.'))
			navigation.cancel();
	});
</script>

<svelte:window
	onbeforeunload={(event) => {
		if (guard && of.dirty) event.preventDefault();
	}}
/>

<form bind:this={element} novalidate onsubmit={send} class={classes}>
	<fieldset disabled={!!blocked} class="flex min-w-0 flex-col gap-5">
		{@render children()}
	</fieldset>
	{#if summary}
		<div data-form-message tabindex="-1" class="mt-5 outline-none">
			<Notice tone="bad" live>
				{summary}
				{#if of.unplaced.length && wrong.length > 1}
					<ul class="mt-1 list-disc pl-5">
						{#each of.unplaced as problem (problem)}<li>{problem}</li>{/each}
					</ul>
				{/if}
			</Notice>
		</div>
	{/if}
	<div class="mt-6 flex flex-wrap items-center gap-2.5">
		<Button type="submit" {look} busy={of.busy} {blocked}>{submit}</Button>
		{#if oncancel}<Button look="quiet" onclick={oncancel}>Cancel</Button>{/if}
		{@render actions?.()}
	</div>
</form>
