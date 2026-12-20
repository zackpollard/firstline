<!-- The shared pieces of these pages in a form, for the tests. -->
<script lang="ts">
	import type { HoursWindow } from '#lib/api/index.ts';
	import { Field, Form, form } from '#lib/ui/index.ts';
	import HoursEditor from './HoursEditor.svelte';
	import PeopleOrder from './PeopleOrder.svelte';

	let { hours, members, send }: { hours: HoursWindow[]; members: string[]; send: (values: object) => Promise<unknown> } =
		$props();
	// svelte-ignore state_referenced_locally
	const it = form({ hours, members }, send);
</script>

<Form of={it} submit="Save">
	<Field name="hours" label="Hours" group><HoursEditor bind:value={it.values.hours} /></Field>
	<Field name="members" label="People" group><PeopleOrder bind:value={it.values.members} /></Field>
</Form>
