import { describe, expect, it } from 'vitest';
import { glob, globPath, isGlob } from './glob.ts';

describe('patterns', () => {
	it('match the whole name, whatever its case', () => {
		expect(glob('mail*', 'Mail SMTP')).toBe(true);
		expect(glob('Mail', 'Mail SMTP')).toBe(false);
		expect(glob('*smtp', 'Mail SMTP')).toBe(true);
		expect(glob('disk ?', 'disk 1')).toBe(true);
		expect(glob('disk ?', 'disk 12')).toBe(false);
		expect(glob('', '')).toBe(true);
	});

	it('cross slashes, unlike a path', () => {
		expect(glob('disk*', 'disk_space./mnt/tank')).toBe(true);
		expect(glob('a?b', 'a/b')).toBe(true);
	});

	it('stop at slashes for runbooks, as the server does there', () => {
		expect(globPath('disk*', 'Disk_space')).toBe(true);
		expect(globPath('disk*', 'disk_space./mnt')).toBe(false);
		expect(globPath('a?b', 'a/b')).toBe(false);
		expect(globPath('disk*/*', 'disk_space./mnt')).toBe(true);
	});

	it('understand sets, ranges and escapes', () => {
		expect(glob('node[1-3]', 'node2')).toBe(true);
		expect(glob('node[^1-3]', 'node2')).toBe(false);
		expect(glob('node[ab]', 'nodeB')).toBe(true);
		expect(glob('a[3-1]', 'a2')).toBe(false);
		expect(glob('a[3-1x]', 'ax')).toBe(true);
		expect(glob('\\*', '*')).toBe(true);
		expect(glob('\\*', 'x')).toBe(false);
	});

	it('take everything else literally', () => {
		expect(glob('a.b', 'axb')).toBe(false);
		expect(glob('cpu (50%)|x+', 'cpu (50%)|x+')).toBe(true);
		expect(glob('-/{}', '-/{}')).toBe(true);
	});

	it('that cannot be read match nothing', () => {
		for (const bad of ['[', '[a', 'a[]', '[-a]', '[a-]', 'x\\']) {
			expect(isGlob(bad), bad).toBe(false);
			expect(glob(bad, bad), bad).toBe(false);
		}
		expect(isGlob('photos*')).toBe(true);
	});
});
