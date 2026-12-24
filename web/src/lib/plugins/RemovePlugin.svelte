<!-- Asks what should become of the things that came from a plugin, and removes it. -->
<script lang="ts">
	import { api, call, type PluginChanged, type PluginDetail } from '#lib/api/index.ts';
	import { listed, visible } from '#lib/format.ts';
	import { Choice, Field, Form, form } from '#lib/ui/index.ts';
	import { keyOf, spoken } from './plugins.ts';

	interface Props {
		plugin: PluginDetail;
		onremoved: (changed: PluginChanged) => Promise<unknown>;
		onclose: () => void;
	}
	let { plugin, onremoved, onclose }: Props = $props();

	const came = $derived([...plugin.items.filter((item) => item.itemId), ...plugin.left]);
	const untouched = $derived(came.filter((item) => !item.changed));
	const changed = $derived(came.filter((item) => item.changed));
	const names = (items: typeof came) => visible(listed(items.map(spoken), 20));
	const capital = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

	let result: PluginChanged;
	const removal = form({ remove: true }, async ({ remove }) => {
		result = await call(
			api.DELETE('/api/v1/plugins/{id}', {
				params: { path: { id: plugin.id }, query: { delete: remove ? untouched.map(keyOf) : [] } }
			})
		);
	});
</script>

<Form of={removal} submit="Remove plugin" look="danger" ondone={() => void onremoved(result)} oncancel={onclose}>
	{#if untouched.length}
		<Field label="What came from it" group>
			<Choice
				bind:value={removal.values.remove}
				options={[
					{ value: true, label: 'Delete it too', help: `This deletes ${names(untouched)}.` },
					{
						value: false,
						label: 'Keep it',
						help: plugin.enabled
							? 'It goes on like something you wrote yourself.'
							: 'It goes on like something you wrote yourself, and counts again although the plugin was off.'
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
	<p class="text-ink-2">
		A login that you entered for it is deleted, unless something else still uses it. To have the plugin again, you need its file.
	</p>
</Form>
