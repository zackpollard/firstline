<!-- What to do when a passkey can't be found, below a try that didn't work. -->
<script lang="ts">
	/** Whether they are in already and it's for something else, which nothing but a passkey does. */
	let { signedIn = false }: { signedIn?: boolean } = $props();
</script>

<details class="text-ink-2">
	<summary class="cursor-pointer font-semibold">No passkey on this device?</summary>
	<ul class="mt-2 list-disc space-y-1.5 pl-5">
		<li>If it's on your phone, choose that when the browser asks, and scan the code. It takes Bluetooth on both.</li>
		<li>If it's in another browser or password manager, open this page there.</li>
		<li>If a chat app opened this page, open it in your own browser.</li>
		<li>If your browser warned about this page's certificate, it refuses passkeys until that's fixed.</li>
		<li>
			{#if signedIn}
				If you've lost it, use another passkey, or ask an admin to remove it under People. If you're the only admin, run <code
					class="break-words"
				>
					firstline remove-passkeys &lt;your email address&gt;
				</code> on the server.
			{:else}
				If you've lost it, sign in another way and remove it in your profile, or ask an admin to remove it under People. If you're
				the only admin and can't sign in, run <code class="break-words">firstline reset-password &lt;your email address&gt;</code> on
				the server.
			{/if}
		</li>
	</ul>
</details>
