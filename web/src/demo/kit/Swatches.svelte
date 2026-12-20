<script lang="ts">
	const neutrals = ['ground', 'surface', 'sunken', 'hover', 'line', 'line-strong', 'ink-3', 'ink-2', 'ink'];
	const tones = ['ok', 'warn', 'bad', 'work', 'idle', 'call'];
</script>

<div class="grid gap-8 lg:grid-cols-[1fr_1fr]">
	<div>
		<div class="flex flex-wrap border border-line">
			{#each neutrals as token (token)}
				<div class="min-w-20 flex-1">
					<div class="h-12" style:background="var(--{token})"></div>
					<p class="px-1.5 py-1 font-mono text-xs">{token}</p>
				</div>
			{/each}
		</div>
		<div class="mt-4 flex flex-wrap border border-line">
			{#each tones as token (token)}
				<div class="min-w-20 flex-1">
					<div class="h-12" style:background="var(--{token})"></div>
					<p
						class="px-1.5 py-1.5 font-medium"
						style:background="var(--{token}-soft)"
						style:color="var(--{token}-text, var(--ink-2))"
					>
						{token}
					</p>
				</div>
			{/each}
		</div>
	</div>
	<div class="space-y-1.5">
		<p class="sign text-4xl">Photos is down</p>
		<p class="sign text-3xl">Page headings, 3xl</p>
		<p class="sign text-xl">Section headings, xl</p>
		<p class="text-lg">Text that leads, lg. The database can't write its log.</p>
		<p>Text, base. Illegal 1lI 0O, and figures that keep their place: <span class="figures">12m 04s</span></p>
		<p class="text-sm text-ink-2">Small print, sm, in ink-2.</p>
		<p class="font-mono text-sm">tank/apps/photos-db 40G 0B 1lI 0O</p>
	</div>
</div>
