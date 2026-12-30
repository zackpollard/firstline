import { describe, expect, it } from 'vitest';
import type { TimelineEntry } from '#lib/api/index.ts';
import { restoredOnReopening, wordsOf } from './entry.ts';

const called = {
	user: (id: string) => (id === 'grace' ? 'Grace' : 'someone who left'),
	component: (id: string) => ({ photos: 'Photos', files: 'Files' })[id] ?? 'a removed component',
	check: (id: string) => (id === 'chk' ? 'photos-db port' : undefined)
};
const ada = { kind: 'user' as const, id: 'ada' };
const system = { kind: 'system' as const };
const entry = (
	kind: TimelineEntry['kind'],
	title: string,
	actor: TimelineEntry['actor'],
	data: object = {},
	createdAt = '2026-12-20T12:00:00Z'
) => ({ kind, title, actor, data, body: '', createdAt }) as TimelineEntry;
const said = (...args: Parameters<typeof entry>) => wordsOf(entry(...args), called);

describe('what the server wrote in the story', () => {
	it('tells who moved a check, and what that corrects', () => {
		const title = 'Photos was removed, because its check belongs to Files';
		const data = { movedFrom: 'photos', movedTo: 'files', checkId: 'chk' };
		expect(said('component', title, ada, data)).toEqual({
			text: 'moved the check “photos-db port” from Photos to Files, so Photos is no longer part of this',
			by: 'first'
		});
		expect(said('component', title, system, { ...data, checkId: 'gone' })).toEqual({
			text: 'A check belongs to Files and not to Photos, so Photos is no longer part of this'
		});
	});

	it('tells an owner who lost their account from one who let go', () => {
		const data = { from: 'user', fromId: 'grace', to: 'none', ownerId: '' };
		expect(said('owner', "Ownership released because the owner's account was disabled", ada, data)).toEqual({
			text: 'Nobody has it any more, because the account of Grace was disabled'
		});
		expect(said('owner', "Ownership released because the owner's account was deleted", ada, { ...data, fromId: 'gone' })).toEqual(
			{
				text: 'Nobody has it any more, because the account of someone who left was deleted'
			}
		);
		expect(said('owner', 'Ownership released', ada, data)).toEqual({ text: 'let go of it', by: 'first' });
		expect(said('owner', 'A person took ownership', ada, { to: 'user' })).toEqual({ text: 'took it', by: 'first' });
	});

	it('tells an impact that came back from one that is new', () => {
		const back = entry('component', 'Photos is affected again', ada, {
			...{ componentId: 'photos', from: 'none', to: 'outage', manualImpact: 'outage' }
		});
		const reopened = { ...entry('reopened', 'Incident reopened', ada), seq: 1 };
		back.seq = 2;
		expect(wordsOf(back, called, [reopened, back])).toEqual({
			text: 'Photos counts as down again, because someone had set that by hand before this was resolved'
		});
		// Set an hour later, or just before it was resolved and reopened in one go.
		for (const other of [
			{ ...reopened, createdAt: '2026-12-20T11:00:00Z' },
			{ ...reopened, seq: 3 }
		])
			expect(wordsOf(back, called, [other, back])).toEqual({ text: 'Photos is affected again', by: 'source' });
	});

	it("doesn't blame whoever wrote it down", () => {
		expect(said('component', 'Photos is affected', { kind: 'agent', id: 'run' })).toMatchObject({ by: 'source' });
		expect(said('component', 'Photos is affected', system)).toEqual({ text: 'Photos is affected' });
		expect(said('component', 'Photos impact set to outage by hand', ada)).toMatchObject({ by: 'last' });
	});

	it('leaves the name out where a reason stands already', () => {
		const ended = "Standing approval for script_sync ended because the script's class changed";
		expect(said('approval', ended, system)).toEqual({ text: ended });
		const title = 'Public title removed, because it contains a word that must never go public';
		expect(said('settings', title, ada, { from: 'Atlas', to: '' })).toEqual({ text: title });
		expect(said('settings', 'Summary changed', ada)).toMatchObject({ by: 'last' });
	});

	it('names somebody before their passkey', () => {
		expect(said('approval', 'Approved docker_restart on atlas with their passkey "Phone"', ada)).toEqual({
			text: 'approved docker_restart on atlas with their passkey "Phone"',
			by: 'first'
		});
		expect(said('approval', 'Approved docker_restart on atlas', ada)).toMatchObject({ by: 'last' });
	});

	it('names the responder only once', () => {
		const title = 'The responder cleared the check “photos-db port”';
		const data = { checkId: 'chk', from: 'firing', to: 'unknown' };
		expect(said('recovery', title, { kind: 'agent', id: 'run' }, data)).toEqual({ text: title });
		const wrong = 'Check “photos-db port” was marked as incorrect';
		expect(said('recovery', wrong, ada, data)).toEqual({ text: wrong, by: 'last' });
		// Somebody else did these to it.
		for (const text of ['The responder was stopped', 'The responder was put on the incident'])
			expect(said('responder', text, ada)).toEqual({ text, by: 'last' });
	});

	it('names somebody who saw a page only once', () => {
		// It used to say that they have it.
		for (const seen of ['Ada saw the page, from the console', 'Ada has it, from the console'])
			expect(said('page', seen, ada)).toEqual({ text: seen });
	});
});

it('knows what reopening brings back', () => {
	const resolved = entry('resolved', 'Incident resolved', ada, { clearedImpacts: { photos: 'outage' } });
	expect(restoredOnReopening([resolved])).toEqual(['photos']);
	expect(restoredOnReopening([resolved, entry('resolved', 'Incident resolved', system)])).toEqual([]);
	expect(restoredOnReopening([])).toEqual([]);
});
