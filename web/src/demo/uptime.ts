import type { Component, Db, Uptime } from './db.ts';

const DAY = 86_400_000;

/** Uptime for one component, from its incidents. Days before it existed have no data. */
export function uptimeOf(db: Db, component: Component, days: number, now: number): Uptime {
	const list: Uptime['days'] = Array.from({ length: days }, (_, i) => {
		const start = Math.floor(now / DAY) * DAY - (days - 1 - i) * DAY;
		const day: Uptime['days'][number] = {
			date: new Date(start).toISOString().slice(0, 10),
			outageSeconds: 0,
			degradedSeconds: 0,
			hasData: start + DAY > Date.parse(component.createdAt),
			worst: 'operational'
		};
		const numbers: number[] = [];
		for (const incident of db.incidents) {
			const part = incident.components.find((c) => c.componentId === component.id);
			if (!part || part.impact === 'none') continue;
			const from = Math.max(start, Date.parse(part.addedAt));
			const to = Math.min(start + DAY, part.recoveredAt ? Date.parse(part.recoveredAt) : now);
			if (to <= from) continue;
			const seconds = Math.round((to - from) / 1000);
			numbers.push(incident.number);
			if (part.impact === 'outage') day.outageSeconds += seconds;
			else day.degradedSeconds += seconds;
		}
		if (day.outageSeconds) day.worst = 'outage';
		else if (day.degradedSeconds) day.worst = 'degraded';
		return numbers.length ? { ...day, incidents: numbers } : day;
	});
	const counted = list.filter((d) => d.hasData);
	const down = counted.reduce((sum, d) => sum + d.outageSeconds, 0);
	return { componentId: component.id, days: list, percent: counted.length ? 100 * (1 - down / (counted.length * 86_400)) : null };
}
