<!-- Creates a token, then shows it once with what to do with it. -->
<script lang="ts">
	import { recordChange } from '#lib/config/setup.ts';
	import { api, call, type ApiToken, type CreatedToken } from '#lib/api/index.ts';
	import { Button, Choice, CodeBlock, Field, Form, form, Input, SecretOnce, Select } from '#lib/ui/index.ts';
	import { labels } from '#lib/words.ts';

	let { onsaved, onclose }: { onsaved: () => Promise<unknown>; onclose: () => void } = $props();

	let made = $state.raw<CreatedToken>();
	const draft = form({ name: '', scope: 'changes' as ApiToken['scope'], days: 90 }, async ({ name, scope, days }) => {
		const expiresAt = days ? new Date(Date.now() + days * 86_400_000).toISOString() : undefined;
		made = await call(api.POST('/api/v1/tokens', { body: { name, scope, ...(expiresAt && { expiresAt }) } }));
		await onsaved();
	});
	const help: Record<ApiToken['scope'], string> = {
		changes: 'Tell Firstline about deploys and other changes, and nothing else. For your build server.',
		read: 'See everything here, and change nothing. For dashboards and scripts.',
		agent: 'Use the same tools as the responder, under the same rules. For an AI agent that runs elsewhere.',
		admin: "Change settings, hosts and rules. It can't manage people or tokens, or approve actions."
	};
	const scopes = (['changes', 'read', 'agent', 'admin'] as const).map((value) => ({
		value,
		label: labels.tokenScope[value],
		help: help[value]
	}));
	const lives = [
		{ value: 30, label: '30 days' },
		{ value: 90, label: '90 days' },
		{ value: 365, label: 'A year' },
		{ value: 0, label: 'Until it is revoked' }
	];
	const example = $derived.by(() => {
		if (made?.token.scope === 'changes') return { label: 'Record a change', code: recordChange() };
		if (made?.token.scope === 'agent')
			return { label: 'The address for your agent, with the token as a bearer token', code: `${location.origin}/mcp` };
		return { label: 'Use it', code: `curl ${location.origin}/api/v1/overview \\\n  -H "Authorization: Bearer $TOKEN"` };
	});
</script>

{#if made}
	<div class="space-y-5">
		<SecretOnce secret={made.secret} label="The token {made.token.name}" />
		<CodeBlock label={example.label} title code={example.code} />
		<Button look="primary" onclick={onclose}>I've copied it</Button>
	</div>
{:else}
	<Form of={draft} submit="Create token" oncancel={onclose}>
		<Field name="name" label="Name" help="What will use it, such as CI deploys."><Input bind:value={draft.values.name} /></Field>
		<Field name="scope" label="It may" group><Choice bind:value={draft.values.scope} options={scopes} /></Field>
		<Field name="expiresAt" label="Works for"><Select bind:value={draft.values.days} options={lives} /></Field>
	</Form>
{/if}
