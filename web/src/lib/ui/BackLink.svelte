<!-- Above a page's title: the list it belongs to. Tall enough to press, without pushing the title down. -->
<script lang="ts">
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';

	let { href, label }: { href: string; label: string } = $props();
</script>

<a
	{href}
	class="-mt-1 mb-1 -ml-1 inline-flex min-h-8 items-center gap-1.5 rounded-sm px-1 text-ink-2 hover:text-ink pointer-coarse:-mt-2 pointer-coarse:min-h-10"
>
	<ArrowLeft class="size-4" />{label}
</a>
