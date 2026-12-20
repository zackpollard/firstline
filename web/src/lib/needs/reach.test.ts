import { describe, expect, it } from 'vitest';
import type { Page, PageDelivery } from '#lib/api/index.ts';
import { outcomeOf, reachNews, reachOf } from './reach.ts';

const now = Date.parse('2026-12-20T03:10:00Z');
const page = (extra: Partial<Page> = {}) =>
	({ status: 'active', createdAt: '2026-12-20T03:00:00Z', nextAt: null, endedAt: null, ...extra }) as Page;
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

	it('waits a moment before it says that there is nobody to tell', () => {
		expect(reachOf(page({ createdAt: '2026-12-20T03:09:55Z' }), [], now)).toBe('sending');
		expect(reachOf(page(), [], now)).toBe('nobody');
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
