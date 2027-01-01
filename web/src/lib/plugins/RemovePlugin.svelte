<!-- Asks what should become of the things that came from a plugin, and removes it. -->
<script lang="ts">
	import { api, ApiError, call, type PluginChanged, type PluginDetail } from '#lib/api/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import { Choice, Field, Form, form } from '#lib/ui/index.ts';
	import { capital, keyOf, spoken, spokenUses } from './plugins.ts';

	interface Props {
		plugin: PluginDetail;
		onremoved: (changed: PluginChanged) => Promise<unknown>;
		onclose: () => void;
	}
	let { plugin, onremoved, onclose }: Props = $props();

	const came = $derived([...plugin.items.filter((item) => item.itemId), ...plugin.left]);
	/** Only reports that stay need their requests afterwards. */
	const going = $derived(came.filter((item) => item.kind === 'monitor' && !item.changed).map((item) => item.title));
	const sentBy = (item: (typeof came)[number]) => (item.changed ? [] : item.monitors.filter((name) => !going.includes(name)));
	const untouched = $derived(came.filter((item) => !item.changed && !sentBy(item).length));
	const sent = $derived(came.filter((item) => sentBy(item).length));
	const changed = $derived(came.filter((item) => item.changed));
	const drafts = $derived(plugin.items.some((item) => item.draft && !item.changed));
	const names = (items: typeof came) => visible(listed(items.map(spoken), 20));

	let result: PluginChanged;
	const removal = form({ remove: true }, async ({ remove }) => {
		try {
			result = await call(
				api.DELETE('/api/v1/plugins/{id}', {
					params: {
						path: { id: plugin.id },
						query: { installed: plugin.sha256, updated: plugin.updatedAt, delete: remove ? untouched.map(keyOf) : [] }
					}
				})
			);
		} catch (error) {
			if (error instanceof ApiError && error.status === 404) throw new ApiError(404, 'Somebody else removed it already.');
			throw error;
		}
	});
</script>

<Form of={removal} submit="Remove plugin" look="danger" ondone={() => void onremoved(result)} oncancel={onclose}>
	{#if untouched.length}
		<Field label="What came from it" group>
			<Choice
				bind:value={removal.values.remove}
				options={[
					{
						value: true,
						label: 'Delete it too',
						help:
							`This deletes ${names(untouched)}.` +
							(going.length
								? " App reports go with all their problem checks, even if they're on. One that was part of an incident stays, turned off, and so does its request."
								: '')
					},
					{
						value: false,
						label: 'Keep it',
						help: [
							plugin.enabled
								? 'It goes on like something you wrote yourself.'
								: 'It goes on like something you wrote yourself, and counts again although the plugin was off.',
							...(drafts ? ['A draft stays one until somebody takes it over.'] : [])
						].join(' ')
					}
				]}
			/>
		</Field>
	{/if}
	{#if changed.length}
		<p>
			{changed[0]!.kind === 'request' ? names(changed) : capital(names(changed))}
			{changed.length > 1 ? 'stay' : 'stays'}, because somebody changed {changed.length > 1 ? 'them' : 'it'} here.
			{#if !plugin.enabled}
				Without the plugin {changed.length > 1 ? 'they count' : 'it counts'} again, although it was off. If you don't want that, delete
				{changed.length > 1 ? 'them' : 'it'} first.
			{/if}
		</p>
	{/if}
	{#each sent as item (item.name)}
		<p>{visible(`${spoken(item)} stays, because the monitor ${listed(sentBy(item), 20)} sends it.`)}</p>
	{/each}
	{#if plugin.uses.length}
		<p>
			{visible(capital(listed(spokenUses(plugin.uses), 20)))}
			{plugin.uses.length > 1 ? 'stop' : 'stops'} working. What you entered for {plugin.uses.length > 1 ? 'them' : 'it'} stays, and
			only the very same file gets it again.
		</p>
	{/if}
	{#if came.some((item) => item.kind === 'toolServer')}
		<p class="text-ink-2">
			Policy rules that name its tools stay. They'd count for another tool server with the same short name, so delete them if
			nothing else needs them.
		</p>
	{/if}
	<p class="text-ink-2">
		{#if plugin.fields.length}A login that you entered for it is deleted, unless something else still uses it.{/if}
		To have the plugin again, you need its file.
	</p>
</Form>
