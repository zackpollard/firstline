<!-- Shows a code that makes the app on someone's phone a way to page them. There's one for Android only. -->
<script lang="ts">
	import Moon from '@lucide/svelte/icons/moon';
	import Smartphone from '@lucide/svelte/icons/smartphone';
	import { api, call, type Channel } from '#lib/api/index.ts';
	import { Button, CopyButton, Glyph } from '#lib/ui/index.ts';

	interface Props {
		/** The person's channels. The list is loaded again when a phone was paired. */
		channels: readonly Channel[];
		/** Opens what makes that phone loud enough for the night. */
		onnight: (channel: Channel) => void;
	}
	let { channels, onnight }: Props = $props();

	let shown = $state.raw<{ link: string; qr: string; until: number; before: ReadonlySet<string> }>();
	let left = $state(0);
	let expired = $state(false);

	const typed = $derived(shown && new URL(shown.link).searchParams);

	/** The phone that came with this code. One that was paired before has a new key, and says so itself. */
	const paired = $derived(shown && channels.find((c) => c.device?.platform && !shown!.before.has(c.id)));

	async function show() {
		expired = false;
		const before = new Set(channels.map((c) => c.id));
		const { link, expiresAt } = await call(api.POST('/api/v1/channels/pairing'));
		const qr = await (await import('qrcode')).toDataURL(link, { width: 208, margin: 4 });
		shown = { link, qr, until: Date.parse(expiresAt), before };
	}

	/** Somebody else may have seen the code, so it stops working too. */
	async function cancel() {
		await call(api.DELETE('/api/v1/channels/pairing'));
		shown = undefined;
	}

	$effect(() => {
		if (!shown || paired) return;
		const { until } = shown;
		const count = () => {
			left = Math.max(0, Math.ceil((until - Date.now()) / 1000));
			if (!left) {
				shown = undefined;
				expired = true;
			}
		};
		count();
		const timer = setInterval(count, 1000);
		return () => clearInterval(timer);
	});
</script>

<div class="flex flex-wrap items-center gap-x-5 gap-y-3 border-b border-line py-4">
	<Smartphone class="size-5 shrink-0 text-ink-2 max-sm:hidden" />
	{#if paired}
		<div class="min-w-0 flex-1 basis-64" role="status">
			<p class="flex items-center gap-2 font-semibold"><Glyph shape="ok" class="text-ok" />{paired.name} is paired</p>
			<p class="text-ink-2">It asks for a test by itself. Check that it arrived.</p>
		</div>
		<Button icon={Moon} onclick={() => onnight(paired)}>Will it wake you?</Button>
		<Button onclick={() => (shown = undefined)}>Done</Button>
	{:else if shown}
		<img width="208" height="208" src={shown.qr} alt="A code for the app on your Android phone" />
		<div class="min-w-0 flex-1 basis-64 space-y-2">
			<p class="font-semibold">Scan this with the Firstline app for Android</p>
			<p class="max-w-prose text-ink-2">
				Whoever scans it gets your pages, so don't share it. If the app is on this phone,
				<a class="underline" href={shown.link}>open it from here</a>.
			</p>
			<p class="text-ink-2" role="timer">
				It works once, for another {Math.floor(left / 60)}:{String(left % 60).padStart(2, '0')}.
			</p>
			<details class="text-ink-2">
				<summary class="min-h-11 py-2.5">Can't scan it?</summary>
				<p class="max-w-prose">
					Type both of these into the app, with the same capital letters. Or copy the whole link and paste it there.
				</p>
				<dl class="my-2 grid grid-cols-[auto_1fr] gap-x-5 gap-y-1">
					<dt>Address</dt>
					<dd class="font-mono break-all text-ink">{typed?.get('server')}</dd>
					<dt>Code</dt>
					<dd class="font-mono break-all text-ink">{typed?.get('code')}</dd>
				</dl>
				<CopyButton text={shown.link} label="Copy the link" />
			</details>
		</div>
		<Button onclick={cancel}>Cancel</Button>
	{:else}
		<div class="min-w-0 flex-1 basis-64">
			<p class="font-semibold">Get pages in the Android app</p>
			<p class="text-ink-2" role="status">
				{#if expired}That code expired. Show a new one.{:else}Show a code here, and scan it with the Firstline app on your Android
					phone.{/if}
			</p>
			<p>
				<a class="link" href="https://github.com/zackpollard/firstline/blob/main/docs/android.md">How to install the app</a>
			</p>
		</div>
		<Button onclick={show}>Pair a phone</Button>
	{/if}
</div>
