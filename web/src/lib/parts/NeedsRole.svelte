<!-- In place of a page that someone's role doesn't let them use, for when they get there by its address. -->
<script lang="ts">
	import type { Role } from '#lib/session.svelte.ts';
	import { Empty } from '#lib/ui/index.ts';
	import { labels } from '#lib/words.ts';

	interface Props {
		role: Role;
		/** What they can't do, as the start of a sentence: "Opening incidents". */
		what: string;
	}
	let { role, what }: Props = $props();
</script>

<Empty title="{what} needs the {labels.role[role].toLowerCase()} role">
	An admin can give it to you, under Settings, People.
</Empty>
