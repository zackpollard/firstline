import { describe, expect, it, vi } from 'vitest';
import { ApiError, newSession, type Versioned } from '#lib/api/index.ts';
import { Resource } from './resource.svelte.ts';
import { ListChanged, ruleList } from './rule-list.ts';

/** A server with one list, which takes a new one only from whoever has seen the one it has. */
async function server(...first: string[]) {
	let version = 1;
	let list = first;
	const now = (): Versioned<string[]> => ({ list, version: String(version) });
	const save = (next: string[]) => {
		list = next;
		version += 1;
		return now();
	};
	const put = vi.fn(async (next: string[], header: { 'If-Match'?: string }) => {
		await new Promise((resolve) => setTimeout(resolve, 2));
		if (next.includes('bad')) throw new ApiError(422, 'refused');
		if (next.includes('files')) throw new ApiError(409, 'this comes from your config files, so change it there');
		if (header['If-Match'] !== `"${version}"`) throw new ApiError(409, 'The rules have changed. Reload them before saving.');
		return save(next);
	});
	const rules = new Resource(async () => now());
	await rules.refresh();
	return { rules, put, now, save, saved: ruleList(rules, put) };
}

describe('changes to a list of rules', () => {
	it('each start from what the one before left, also when that failed', async () => {
		const { saved, now } = await server('a', 'b', 'c');
		const results = await Promise.allSettled([
			saved.change((all) => all.filter((it) => it !== 'a')),
			saved.change((all) => [...all, 'bad']),
			saved.change((all) => all.filter((it) => it !== 'b'))
		]);
		expect(results.map((r) => r.status)).toEqual(['fulfilled', 'rejected', 'fulfilled']);
		expect(now().list).toEqual(['c']);
	});

	it("don't undo what someone else saved, and bring in the new list", async () => {
		const { saved, rules, now, save } = await server('a', 'b');
		save(['a', 'b', 'theirs']);
		await expect(saved.change((all) => all.slice(1))).rejects.toThrow(ListChanged);
		expect(now().list).toEqual(['a', 'b', 'theirs']);
		expect(rules.data!.list).toEqual(['a', 'b', 'theirs']);
		await saved.change((all) => all.slice(1));
		expect(now().list).toEqual(['b', 'theirs']);
	});

	it('are based on the list that a form was opened with, until the person knows better', async () => {
		const { saved, rules, now, save } = await server('a');
		const commit = saved.begin();
		save(['a', 'theirs']);
		await rules.refresh(); // As an event does, while the form is open.
		await expect(commit((all) => [...all, 'mine'])).rejects.toThrow(ListChanged);
		await commit((all) => [...all, 'mine']);
		expect(now().list).toEqual(['a', 'theirs', 'mine']);
	});

	it('are refused here when the version got lost on the way, because the server would take them', async () => {
		const { saved, rules, put } = await server('a');
		rules.set({ list: ['a'], version: '' });
		await expect(saved.change((all) => [...all, 'b'])).rejects.toThrow(/removes the ETag header/);
		await expect(saved.begin()((all) => [...all, 'b'])).rejects.toThrow(/removes the ETag header/);
		expect(put).not.toHaveBeenCalled();
	});

	it("aren't sent any more once the person who made them has signed out", async () => {
		const { saved, save, put, now } = await server('a', 'b', 'c');
		put.mockImplementationOnce(async (next) => {
			newSession();
			return save(next);
		});
		const first = saved.change((all) => all.slice(1));
		const second = saved.change((all) => all.slice(1));
		await first;
		await expect(second).rejects.toMatchObject({ status: 401 });
		expect(put).toHaveBeenCalledOnce();
		expect(now().list).toEqual(['b', 'c']);
	});

	it("pass on the server's reason when it isn't about the version", async () => {
		const { saved } = await server('a');
		await expect(saved.change((all) => [...all, 'files'])).rejects.toThrow('this comes from your config files');
	});
});
