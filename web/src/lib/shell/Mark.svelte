<!--
  The Firstline mark: an F in two stencilled pieces, cut at 45 degrees like site markings. The top
  piece is the first line. static/icon.svg has the same shapes.
-->
<script lang="ts">
	let { class: classes = 'size-6' }: { class?: string } = $props();
</script>

<svg viewBox="0 0 32 32" class={classes} aria-hidden="true">
	<path class="fill-[#d9480f]" d="M3 3h27l-7.5 7.5H3Z" />
	<path fill="currentColor" d="M3 13h18l-7.5 7.5H11V29H3Z" />
</svg>
