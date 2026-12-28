import { cleanup, render, screen } from '@testing-library/svelte';
import { afterEach, describe, expect, it } from 'vitest';
import type { Runner, ToolSpec } from '#lib/api/index.ts';
import { live } from '#lib/data/index.ts';
import { clearShared } from '#lib/data/shared.svelte.ts';
import RunnerDetails from '../../routes/(app)/responder/runners/RunnerDetails.svelte';
import { signInToDemo } from '../../test-helpers.ts';
import { asksForTheRest, onlyIfApproved, toolsOf } from './runners.ts';

const tool = (name: string, kind: ToolSpec['class'], extra: Partial<ToolSpec> = {}): ToolSpec => ({
	...{ name, class: kind, description: `Does ${name}.`, schema: {} },
	...extra
});
const all = [
	tool('read_file', 'read'),
	tool('docker_restart', 'operate'),
	tool('systemd_restart', 'operate'),
	tool('script_tidy', 'operate'),
	tool('run_command', 'dangerous')
];
const entry = tool('ask_for_the_rest', 'platform', { lists: { tools: ['docker_*'] } });

describe('a host that lets the responder ask for the rest', () => {
	it('says so with an entry that isn’t a tool', () => {
		expect(asksForTheRest({ tools: all })).toBe(false);
		expect(asksForTheRest({ tools: [...all, entry] })).toBe(true);
		expect(toolsOf({ tools: [...all, entry] })).toEqual(all);
	});

	it('offers more than its file switches on', () => {
		const names = (tools: ToolSpec[]) => all.filter((it) => onlyIfApproved({ tools }, it)).map((it) => it.name);
		expect(names([...all, entry])).toEqual(['systemd_restart']);
		expect(names([...all, { ...entry, lists: {} }])).toEqual(['docker_restart', 'systemd_restart']);
		expect(names(all)).toEqual([]);
	});

	it('is told on its page', async () => {
		const demo = await signInToDemo();
		const runner = (tools: ToolSpec[]): Runner => ({ ...demo.world.db.runners[0]!, tools });
		const { rerender } = render(RunnerDetails, { runner: runner([...all, entry]) });
		expect(screen.getByText(/^This host lets the responder ask for everything that isn’t listed\./).textContent).toMatch(
			/unless they allowed it for\s+the rest of the incident or one of your rules allows exactly that\./
		);
		expect(screen.queryByText('ask_for_the_rest')).toBeNull();
		expect(screen.getAllByText(/Its file doesn’t switch this on, so it counts as not listed\./)).toHaveLength(1);
		await rerender({ runner: runner(all) });
		expect(screen.queryByText(/^This host lets the responder ask/)).toBeNull();
		demo.stop();
	});
});
afterEach(() => {
	cleanup();
	live.stop();
	clearShared();
});
