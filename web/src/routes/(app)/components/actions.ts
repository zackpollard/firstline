import ArrowDown from '@lucide/svelte/icons/arrow-down';
import ArrowUp from '@lucide/svelte/icons/arrow-up';
import { api, call, type Component } from '#lib/api/index.ts';
import { moved } from '#lib/config/order.ts';
import { shared } from '#lib/data/index.ts';
import { listed, plural } from '#lib/format.ts';
import { confirm, type MenuItem } from '#lib/ui/index.ts';

/** Asks before deleting a component, with what goes along with it. Resolves to whether it's gone. */
export async function removeComponent(component: Component): Promise<boolean> {
	// Only these two lists know, so they're asked now rather than kept up to date all the time.
	const [checks, rules] = await Promise.all([call(api.GET('/api/v1/checks')), call(api.GET('/api/v1/check-rules'))]);
	const own = checks.filter((c) => c.componentId === component.id).length;
	const placing = rules.filter((r) => r.componentId === component.id).length;
	const needing = (shared.components.data ?? []).filter((c) => c.dependsOn.includes(component.id)).map((c) => c.name);
	return confirm({
		title: `Delete ${component.name}?`,
		effects: [
			"Its uptime and its place in past incidents are lost. This can't be undone.",
			...(own ? [`${plural(own, 'check')} ${own === 1 ? 'stays' : 'stay'}, without a component.`] : []),
			...(placing
				? [
						`${plural(placing, 'check rule')} that ${placing === 1 ? 'points' : 'point'} to it ${placing === 1 ? 'is' : 'are'} deleted.`
					]
				: []),
			...(needing.length ? [`${listed(needing)} no longer ${needing.length === 1 ? 'needs' : 'need'} it.`] : []),
			...(component.public ? ['It disappears from the status page.'] : [])
		],
		action: 'Delete component',
		danger: true,
		run: async () => {
			await call(api.DELETE('/api/v1/components/{id}', { params: { path: { id: component.id } } }));
			await shared.components.refresh();
		}
	});
}

/** Why an item can't move, if it can't. Moving one rewrites its neighbours too, which config files may own. */
export function cantMove<T extends { id: string; managed: boolean; position: number }>(
	list: readonly T[],
	item: T,
	by: -1 | 1
): string | false {
	const writes = moved(list, item.id, by);
	if (!writes.length) return by < 0 ? "It's already first" : "It's already last";
	return writes.some((write) => write.item.managed) && 'The order here comes from your config files';
}

async function move(list: readonly Component[], component: Component, by: -1 | 1) {
	for (const { item, position } of moved(list, component.id, by)) {
		const { name, slug, description, groupId, runnerId, dependsOn, critical, alwaysPage } = item;
		const body = { name, slug, description, dependsOn, public: item.public, critical, alwaysPage, position };
		await call(
			api.PUT('/api/v1/components/{id}', {
				params: { path: { id: item.id } },
				body: { ...body, ...(groupId && { groupId }), ...(runnerId && { runnerId }) }
			})
		);
	}
	await shared.components.refresh();
}

/** Menu items that move a component within its group. */
export function moveItems(component: Component): MenuItem[] {
	const group = (shared.components.data ?? []).filter((c) => c.groupId === component.groupId);
	return [
		{ label: 'Move up', icon: ArrowUp, blocked: cantMove(group, component, -1), run: () => move(group, component, -1) },
		{ label: 'Move down', icon: ArrowDown, blocked: cantMove(group, component, 1), run: () => move(group, component, 1) }
	];
}
