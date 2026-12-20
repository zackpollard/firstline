import { describe, expect, it } from 'vitest';
import type { IncidentComponent } from '#lib/api/index.ts';
import { byHand, hit, setByHand, was } from './affected.ts';

const part = (extra: Partial<IncidentComponent>): IncidentComponent => ({
	...{ componentId: 'cmp', impact: 'none', checkImpact: 'none', manualImpact: null, worstImpact: 'none' },
	...{ root: false, addedAt: '2026-12-20T03:00:00Z', recoveredAt: null },
	...extra
});

it('shows what it is now, and what it was once it is over', () => {
	expect(hit(part({ impact: 'degraded', worstImpact: 'outage' }))).toBe('degraded');
	const over = part({ worstImpact: 'outage', recoveredAt: '2026-12-20T04:00:00Z' });
	expect(hit(over)).toBe('outage');
	expect(was(over)).toBe('Was down');
});

describe('byHand', () => {
	it('says nothing when only the checks decide', () => {
		expect(byHand(part({ impact: 'outage', checkImpact: 'outage' }))).toBeUndefined();
	});

	it('puts what was set beside what the checks say', () => {
		const said = (manualImpact: 'degraded' | 'outage', checkImpact: IncidentComponent['checkImpact']) =>
			byHand(part({ manualImpact, checkImpact }));
		expect(said('outage', 'none')).toBe('Set to outage by hand. No check says so.');
		expect(said('outage', 'degraded')).toBe('Set to outage by hand. Its checks only say degraded.');
		expect(said('outage', 'outage')).toBe('Set to outage by hand, and its checks say the same.');
		expect(said('degraded', 'outage')).toBe("Set to degraded by hand, but its checks say it's worse: outage.");
	});
});

it('finds what keeps an incident open', () => {
	const components = [part({ componentId: 'a' }), part({ componentId: 'b', manualImpact: 'degraded' })];
	expect(setByHand({ components }).map((p) => p.componentId)).toEqual(['b']);
});
