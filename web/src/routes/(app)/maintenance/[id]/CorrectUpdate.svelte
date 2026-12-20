<!-- Corrects something that was already published, such as a typo or a wrong time. -->
<script lang="ts">
	import { untrack } from 'svelte';
	import { api, call, type Update } from '#lib/api/index.ts';
	import PrivateWarning from '#lib/parts/PrivateWarning.svelte';
	import { Dialog, Field, Form, form, Textarea, toast } from '#lib/ui/index.ts';

	interface Props {
		update: Update;
		ondone: () => Promise<unknown>;
		onclose: () => void;
	}
	let { update, ondone, onclose }: Props = $props();

	const it = untrack(() =>
		form({ body: update.body }, async (body) => {
			await call(api.PATCH('/api/v1/updates/{id}', { params: { path: { id: update.id } }, body }));
			toast.ok('Corrected on the status page.');
			await ondone();
		})
	);
</script>

<Dialog open title="Correct this update" description="Visitors see the new text." {onclose}>
	<Form of={it} submit="Save correction" ondone={onclose} oncancel={onclose}>
		<Field name="body" label="Update"><Textarea rows={4} bind:value={it.values.body} /></Field>
		<PrivateWarning text={it.values.body} />
	</Form>
</Dialog>
