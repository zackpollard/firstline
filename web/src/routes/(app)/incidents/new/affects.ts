import type { Component, IncidentComponent } from '#lib/api/index.ts';
import { joinNames } from '#lib/room/public.ts';

/** The update that Firstline posts when someone doesn't write one. It names public components and nothing else. */
export function affects(
	parts: readonly Pick<IncidentComponent, 'componentId' | 'impact'>[],
	components: readonly Component[]
): string {
	const names = parts.flatMap(({ componentId, impact }) => {
		const component = components.find((c) => c.id === componentId);
		return component?.public && impact !== 'none' ? [component.name] : [];
	});
	return `We're investigating a problem${names.length ? ` with ${joinNames(names)}` : ''}.`;
}
