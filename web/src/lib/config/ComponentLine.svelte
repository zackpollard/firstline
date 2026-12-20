<!-- A component by name with its status as a shape, as a link. For trees and lists of what's affected. -->
<script lang="ts">
	import { resolve } from '$app/paths';
	import type { Component } from '#lib/api/index.ts';
	import { Status } from '#lib/ui/index.ts';

	let { component, class: classes = '' }: { component: Component; class?: string } = $props();
</script>

<a href={resolve(`components/${component.id}`)} class={['group inline-flex max-w-full items-baseline gap-2', classes]}>
	<Status group="componentStatus" value={component.status} look="glyph" class="relative top-[0.1em] shrink-0" />
	<span class="link min-w-0 group-hover:decoration-current">{component.name}</span>
</a>
