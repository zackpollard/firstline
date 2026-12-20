import { expect, it } from 'vitest';
import type { OnCall } from '#lib/api/index.ts';
import { whoHears } from './oncall.ts';

const person = (userId: string, extra = {}) => ({
	userId,
	channels: 1,
	urgentChannels: 1,
	inHours: true,
	nextHours: null,
	viaRotaId: null,
	...extra
});
const onCall = (steps: ReturnType<typeof person>[][], heldUntil: string | null = null) =>
	({
		rotas: [],
		overrides: [],
		policies: [{ id: 'p', isDefault: true, repeat: 2, steps: steps.map(() => ({ targets: [], waitMinutes: 10 })) }],
		now: [{ policyId: 'p', heldUntil, steps: steps.map((people) => ({ people })) }]
	}) as unknown as OnCall;
const name = (id: string) => id;

it('names people in the order they hear of it, each once', () => {
	expect(whoHears(onCall([[person('Ada')], [person('Grace'), person('Ada')], [person('Linus')]]), name, false)).toBe(
		'Pages Ada straight away, then Grace after 10 minutes and Linus after 20 minutes, until someone acknowledges.'
	);
});

it('leaves out people who are off, unless it is urgent', () => {
	const now = onCall([[person('Ada', { inHours: false })], [person('Grace')]]);
	expect(whoHears(now, name, false)).toBe('Pages Grace straight away, until someone acknowledges.');
	expect(whoHears(now, name, true)).toBe('Pages Ada straight away, then Grace after 10 minutes, until someone acknowledges.');
});

it('says when it waits, and when nobody can be reached', () => {
	expect(whoHears(onCall([[person('Ada', { inHours: false })]], '2026-12-20T09:00:00Z'), name, false)).toMatch(/waits until/);
	expect(whoHears(onCall([[person('Ada', { channels: 0, urgentChannels: 0 })]]), name, true)).toMatch(/no one/);
});

it('tells ways for any page from ways for urgent ones', () => {
	const now = onCall([[person('Ada', { channels: 0 })]]);
	expect(whoHears(now, name, false)).toBe('Only an urgent page would reach anyone now. This one would reach nobody.');
	expect(whoHears(now, name, true)).toBe('Pages Ada straight away, until someone acknowledges.');
});

it('follows the policy of what it is about', () => {
	const now = onCall([[person('Ada')]]);
	now.policies.push({ ...now.policies[0]!, id: 'own', isDefault: false });
	now.now.push({ policyId: 'own', heldUntil: null, steps: [{ people: [person('Grace')] }] });
	expect(whoHears(now, name, false, 'own')).toBe('Pages Grace straight away, until someone acknowledges.');
	expect(whoHears(now, name, false, null)).toBe('Pages Ada straight away, until someone acknowledges.');
});
