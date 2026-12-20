<!-- Who did something, inside a sentence: "Status: Identified by the responder". -->
<script lang="ts">
	import type { Actor } from '#lib/api/index.ts';
	import { names } from '#lib/data/index.ts';

	let { actor }: { actor: Actor } = $props();
	const name = $derived.by(() => {
		switch (actor.kind) {
			case 'user':
				return actor.id ? names.user(actor.id) : 'someone';
			case 'agent':
				return 'the responder';
			case 'token':
				return 'a connected agent';
			case 'provider':
				return 'a paging provider';
			case 'system':
				return 'Firstline';
		}
	});
</script>

<span>{name}</span>
