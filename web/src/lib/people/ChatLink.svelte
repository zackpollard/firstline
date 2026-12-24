<!-- Proves whose account in a chat app somebody is: they open the bot from here, or send it a code. -->
<script lang="ts">
	import { api, call, explain } from '#lib/api/index.ts';
	import { Button, CodeBlock } from '#lib/ui/index.ts';

	interface Props {
		kind: string;
		help: string;
		/** The settings of a bot that isn't saved yet, once there are enough. */
		config?: Record<string, string> | undefined;
		/** The person's own channel that is there already, to use the bot it has. */
		channelId?: string;
		onlink: (id: string, code: string) => void;
	}
	let { kind, help, config, channelId = '', onlink }: Props = $props();
	/** What the app needs to be sent, when its link can't do that by itself. */
	let text = $state('');
	let link = $state(''),
		qr = $state(''),
		status = $state(''),
		busy = $state(false);
	let current = 0;
	let remaining = $state(0);
	const bot = $derived(channelId || (config && JSON.stringify(config)));
	$effect(() => {
		void bot;
		return () => {
			current++;
			link = '';
			qr = '';
			text = '';
			status = '';
			busy = false;
		};
	});
	async function connect() {
		const request = ++current;
		const expires = Date.now() + 600000;
		busy = true;
		status = 'Getting a link…';
		try {
			const result = await call(
				api.POST('/api/v1/channels/link', { body: { kind, ...(channelId ? { channelId } : { config: config ?? {} }) } })
			);
			const image = await (await import('qrcode')).toDataURL(result.link, { width: 160, margin: 4 });
			if (request !== current) return;
			link = result.link;
			qr = image;
			text = result.text;
			status = text ? 'Waiting for your message.' : 'Waiting for Start.';
			remaining = Math.ceil((expires - Date.now()) / 1000);
			while (Date.now() < expires) {
				await new Promise((resolve) => setTimeout(resolve, 1000));
				if (request !== current) return;
				remaining = Math.max(0, Math.ceil((expires - Date.now()) / 1000));
				if (!remaining) break;
				const check = await call(api.POST('/api/v1/channels/link', { body: { kind, code: result.code } }));
				if (request !== current) return;
				if (check.account) {
					onlink(check.account, result.code);
					status = channelId ? 'Linked.' : 'Linked. Save this channel to finish.';
					return;
				}
			}
			status = 'This link expired. Get a new one.';
		} catch (error) {
			if (request === current)
				status = Date.now() >= expires ? 'This link expired. Get a new one.' : `Could not link this account. ${explain(error)}`;
		} finally {
			if (request === current) {
				busy = false;
				link = '';
				qr = '';
				text = '';
			}
		}
	}
</script>

<div class="space-y-2 rounded-lg border border-line p-3 text-sm">
	<p>{help}</p>
	{#if link}
		<div class="flex flex-wrap items-center gap-3">
			<img width="144" height="144" src={qr} alt="Scan to open the same link on your phone" />
			<span role="timer">{Math.floor(remaining / 60)}:{String(remaining % 60).padStart(2, '0')} left</span>
			<a class="underline" href={link} target="_blank" rel="noreferrer">Open chat</a>
		</div>
		{#if text}<CodeBlock code={text} label="Message to the bot" title wrap />{/if}
	{:else}
		<Button size="small" disabled={busy || !bot} onclick={connect}>
			{status.startsWith('This link expired') ? 'Get a new link' : 'Link my account'}
		</Button>
	{/if}
	<p role="status" class="text-ink-2">{status}</p>
</div>
