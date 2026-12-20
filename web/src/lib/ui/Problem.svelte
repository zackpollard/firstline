<!-- Something that couldn't be loaded, with what to do about it. `Loadable` uses it; pages rarely need to. -->
<script lang="ts">
	import type { ApiError } from '#lib/api/index.ts';
	import Button from './Button.svelte';
	import Glyph from './Glyph.svelte';

	interface Props {
		error: ApiError;
		retry?: () => unknown;
	}
	let { error, retry }: Props = $props();

	const [title, body] = $derived.by((): [string, string] => {
		switch (error.status) {
			case 404:
				return ["This doesn't exist any more", 'It may have been deleted, or the link is wrong.'];
			case 403:
				return ["You can't see this", error.message];
			case 0:
				return ["Can't reach Firstline", 'Check your connection.'];
			case 502:
			case 503:
			case 504:
				return ["Firstline isn't answering", 'It may be restarting.'];
			default:
				return ["This didn't load", error.message];
		}
	});
</script>

<div class="max-w-prose py-8" role="alert">
	<p class="sign flex items-center gap-2.5 text-xl"><Glyph shape="stop" class="text-bad" />{title}</p>
	<p class="mt-1.5 text-ink-2">{body}</p>
	{#if retry && error.status !== 404 && error.status !== 403}
		<div class="mt-4"><Button onclick={retry}>Try again</Button></div>
	{/if}
</div>
