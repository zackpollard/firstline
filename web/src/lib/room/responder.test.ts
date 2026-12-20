import { describe, expect, it } from 'vitest';
import type { Run } from '#lib/api/index.ts';
import { doing, usage } from './responder.ts';

const now = Date.parse('2026-12-20T03:00:00Z');
const run = (status: Run['status'], extra: Partial<Run> = {}) =>
	({ status, failures: 0, error: '', nextAt: null, ...extra }) as Run;

describe('doing', () => {
	it('tells waiting for you from waiting for nothing', () => {
		expect(doing(run('waiting'))).toMatchObject({ state: 'standing-by', needsPerson: false });
		expect(doing(run('waiting'), { questions: 1 })).toMatchObject({
			state: 'waiting',
			needsPerson: true,
			detail: 'It needs an answer.'
		});
	});

	it('says both when it works and waits at the same time', () => {
		const said = doing(run('working'), {
			running: 'http_check on atlas',
			approvals: [{ tool: 'storage__set_quota' }, { tool: 'storage__set_quota' }],
			questions: 2
		});
		expect(said.says).toBe('Working, and waiting for you');
		expect(said.detail).toBe('Running http_check on atlas. It also needs a yes or no to storage__set_quota and 2 answers.');
	});

	it("doesn't tell someone who can only read along that it waits for them", () => {
		expect(doing(run('waiting'), { questions: 1, mine: false }).says).toBe('Waiting for a person');
		expect(doing(run('working'), { questions: 1, mine: false }).says).toBe('Working, and waiting for a person');
	});

	it('explains a retry and a handover with the reason it got', () => {
		const retry = run('queued', { failures: 1, error: 'The API was overloaded.', nextAt: '2026-12-20T03:01:00Z' });
		expect(doing(retry, { now })).toMatchObject({ state: 'retrying', detail: 'The last try failed: The API was overloaded.' });
		expect(doing(run('handed_over', { error: 'It used its 20 actions.' }))).toMatchObject({
			needsPerson: true,
			detail: 'It used its 20 actions.'
		});
	});

	it('has an answer without a run, and for every way one ends', () => {
		expect(doing(undefined).state).toBe('none');
		for (const status of ['queued', 'done', 'stopped', 'handed_over'] as const) expect(doing(run(status)).says).not.toBe('');
	});
});

describe('usage', () => {
	const used = { activeMs: 6.9 * 60_000, actions: 17, costUsd: 0.614 };

	it('shows what is used of each limit, and warns from four fifths', () => {
		const rows = usage(used, { maxMinutes: 60, maxActions: 20, maxCostUsd: 5 });
		expect(rows.map((r) => r.says)).toEqual(['6 of 60', '17 of 20', '$0.61 of $5.00']);
		expect(rows.map((r) => r.nearly)).toEqual([false, true, false]);
	});

	it('treats a cost of 0 as no limit, but 0 actions as none allowed', () => {
		const rows = usage(used, { maxMinutes: 60, maxActions: 0, maxCostUsd: 0 });
		expect(rows[2]!.says).toBe('$0.61');
		expect(rows[1]!.says).toBe('17 of 0');
	});
});
