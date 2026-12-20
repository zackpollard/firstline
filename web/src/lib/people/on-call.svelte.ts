import { api, call, type OnCall } from '#lib/api/index.ts';
import { resource, shared, type Resource } from '#lib/data/index.ts';
import { nextChange } from './ladder.ts';

/** Who's on call, kept current. Call it while the component initialises, like `resource`. */
export function onCall(): Resource<OnCall> {
	const oncall = resource((signal) => call(api.GET('/api/v1/oncall', { signal })), { on: ['settings.changed'] });
	// Nothing is published when a turn ends or someone's hours start, but both are known ahead of time.
	$effect(() => {
		if (!oncall.data) return;
		const next = nextChange(oncall.data, shared.users.data ?? [], Date.now());
		if (next === undefined) return;
		const timer = setTimeout(() => void oncall.refresh(), Math.min(next - Date.now() + 1_000, 86_400_000));
		return () => clearTimeout(timer);
	});
	return oncall;
}
