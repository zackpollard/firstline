import { describe, expect, it } from 'vitest';
import type { Page, PageDelivery } from '#lib/api/index.ts';
import { outcomeOf, reachNews, reachOf } from './reach.ts';

const now = Date.parse('2026-12-20T03:10:00Z');
const page = (extra: Partial<Page> = {}) =>
	({ status: 'active', round: 0, createdAt: '2026-12-20T03:00:00Z', nextAt: null, endedAt: null, ...extra }) as Page;
const delivery = (status: PageDelivery['status'], extra: Partial<PageDelivery> = {}) =>
	({
		status,
		channelKind: 'ntfy',
		attempts: 1,
		error: '',
		round: 0,
		step: 0,
		createdAt: '2026-12-20T03:00:00Z',
		...extra
	}) as PageDelivery;

describe('reachOf', () => {
	it('is sure that nobody was told only once every message has failed', () => {
		const error = 'could not reach the provider';
		expect(reachOf(page(), [delivery('failed', { error })], now)).toBe('failing');
		expect(reachOf(page(), [delivery('pending', { error })], now)).toBe('failing');
		expect(reachOf(page(), [delivery('pending', { attempts: 0 })], now)).toBe('sending');
		expect(reachOf(page(), [delivery('failed', { error }), delivery('sent')], now)).toBe('reached');
	});

	it('waits for the other messages of a step before it says that every one failed', () => {
		const failed = delivery('failed', { error: 'Telegram answered 403', round: 0, step: 0 });
		const beside = (status: PageDelivery['status'], step = 0) => delivery(status, { attempts: 0, round: 0, step });
		expect(reachOf(page(), [failed, beside('sending')], now)).toBe('sending');
		expect(reachOf(page(), [failed, beside('pending')], now)).toBe('sending');
		// The next step going out doesn't undo that the one before it reached nobody.
		expect(reachOf(page(), [failed, beside('sending', 1)], now)).toBe('failing');
	});

	it('knows a page that waits because somebody is asked in their chat first', () => {
		const because = (kind: Page['reasons'][number]['kind']) => [{ kind, text: 'Restart it?', at: '2026-12-20T03:00:00Z' }];
		const asked = page({ nextAt: '2026-12-20T03:30:00Z', reasons: because('approval') });
		expect(reachOf(asked, [], now)).toBe('asked');
		expect(reachNews(asked, [], now)).toBeUndefined();
		expect(reachOf(asked, undefined, now)).toBeUndefined();
		expect(reachOf(asked, [], Date.parse('2026-12-20T03:31:00Z'))).toBe('nobody');
		expect(reachOf({ ...asked, reasons: because('severity') }, [], now)).toBe('nobody');
		// Once it goes out it's like any other.
		expect(reachOf(asked, [delivery('sent')], now)).toBe('reached');
	});

	it('waits a moment before it says that there is nobody to tell', () => {
		expect(reachOf(page({ createdAt: '2026-12-20T03:09:55Z' }), [], now)).toBe('sending');
		expect(reachOf(page(), [], now)).toBe('nobody');
	});

	it('looks at the round that is going on, as the list of what is waiting does', () => {
		const error = 'could not reach the provider';
		const sent = [delivery('sent'), delivery('failed', { error, round: 1 })];
		expect(reachOf(page(), sent, now)).toBe('reached');
		expect(reachOf(page({ round: 1 }), sent, now)).toBe('failing');
		expect(reachOf(page({ round: 1 }), sent.slice(1), now)).toBe('failing');
	});

	it("doesn't take a round that has just begun for a sign that the one before it reached nobody", () => {
		// The page became urgent, so the server started over at once. It sets no time for that.
		const raised = page({ round: 1, updatedAt: '2026-12-20T03:09:55Z' });
		for (const before of [[], [delivery('sent')]]) {
			expect(reachOf(raised, before, now)).toBe('sending');
			expect(reachNews(raised, before, now)).toBeUndefined();
		}
		// Nothing went out in this round either, and that's all that can be said.
		expect(reachNews(raised, [delivery('sent')], now + 60_000)!.says).toBe('This round of paging reaches nobody.');
	});

	it('claims nothing before the messages are loaded', () => {
		expect(reachOf(page(), undefined, now)).toBeUndefined();
		expect(reachNews(page(), undefined, now)).toBeUndefined();
	});
});

describe('reachNews', () => {
	it('says why nothing got through, once for each kind of channel', () => {
		const failed = [
			delivery('failed', { error: 'Telegram answered 403', channelKind: 'telegram' }),
			delivery('failed', { error: 'older' }),
			delivery('failed', { error: 'could not reach the provider', channelKind: 'email' }),
			delivery('failed', { error: 'could not reach the provider', createdAt: '2026-12-20T03:05:00Z' })
		];
		expect(reachNews(page(), failed, now, '#142')).toMatchObject({
			says: 'Nobody has been told.',
			why: 'Every message about #142 has failed so far. Telegram: Telegram answered 403; ntfy and Email: could not reach the provider. Firstline keeps trying.'
		});
	});

	it("doesn't say that nobody was told when someone may have been in an earlier round", () => {
		const failed = [delivery('failed', { error: 'ntfy answered 500', round: 1 })];
		const news = reachNews(page({ round: 1 }), failed, now, '#142')!;
		expect(news.says).toBe('This round of paging reaches nobody.');
		expect(news.why).toBe(
			'Every message about #142 has failed so far in this round. ntfy: ntfy answered 500. Firstline keeps trying.'
		);
		expect(news.todo).toMatch(/^Whoever was told before hasn't answered/);
	});

	it("doesn't guess why the last round reached nobody while it waits for the next", () => {
		const paused = page({ round: 1, nextAt: '2026-12-20T03:12:00Z' });
		for (const before of [[], [delivery('failed', { error: 'ntfy answered 500' })]]) {
			expect(reachOf(paused, before, now)).toBe('missed');
			expect(reachNews(paused, before, now)!.says).toBe('The last round of paging reached nobody.');
			expect(reachNews(paused, before, now)!.why).toMatch(/^Either every message about this failed, or .* again at \d\d:12\.$/);
		}
	});

	it('tells a page that nobody answered from one that nobody got', () => {
		const ended = page({ status: 'exhausted', endedAt: '2026-12-20T03:08:00Z' });
		expect(reachNews(ended, undefined, now)?.says).toBe('Nobody has answered.');
		// One message that got through is enough for it to end like this, so it doesn't say who was reached.
		expect(reachNews(ended, undefined, now)?.why).toMatch(/^The page about this went through the whole escalation/);
		expect(reachNews(ended, undefined, now)?.why).toMatch(/again at \d\d:38/);
		expect(reachNews(ended, undefined, now + 86_400_000)?.why).toMatch(/again soon/);
	});

	it('has nothing to say while somebody has it', () => {
		expect(reachNews(page(), [delivery('sent')], now)).toBeUndefined();
		expect(reachNews(page({ status: 'acked' }), [], now)).toBeUndefined();
	});
});

describe('outcomeOf', () => {
	const said = (...sent: (PageDelivery['status'] | PageDelivery)[]) =>
		outcomeOf(sent.map((one) => (typeof one === 'string' ? delivery(one) : one)));

	it('has nothing to add when everything got through', () => {
		expect(said('sent', 'acked')).toBe('');
	});

	it('says one thing for all of them when they ended the same way', () => {
		expect(said('failed', 'failed')).toBe('Nothing got through.');
		expect(said('dropped')).toBe('It was stopped, and may not have got through.');
		expect(said(delivery('pending', { attempts: 0 }), 'sending')).toBe('On its way.');
		expect(said('pending')).toBe("It hasn't got through yet, and is being sent again.");
	});

	it('says what became of the rest only when it is the same for all of it', () => {
		expect(said('failed', 'sent', 'acked')).toBe('ntfy failed, the rest got through.');
		expect(said('failed', 'pending')).toBe('ntfy failed, the rest is still on its way.');
		expect(said('failed', 'dropped')).toBe('ntfy failed, the rest was stopped.');
		expect(said('failed', 'sent', 'pending')).toBe('ntfy failed, 1 got through and 1 is still on the way.');
		expect(said('failed', 'sent', 'sending', 'pending', 'dropped')).toBe(
			'ntfy failed, 1 got through, 2 are still on the way and 1 was stopped.'
		);
		expect(said('sent', 'dropped', 'dropped')).toBe('1 got through and 2 were stopped.');
	});
});
