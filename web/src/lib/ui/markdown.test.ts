import { describe, expect, it } from 'vitest';
import { renderMarkdown } from './markdown.ts';

describe('renderMarkdown', () => {
	it('keeps plain formatting', () => {
		const html = renderMarkdown('**Bold** and `code`\n\n- one\n- two\n\n| a | b |\n| - | - |\n| 1 | 2 |');
		expect(html).toContain('<strong>Bold</strong>');
		expect(html).toContain('<li>one</li>');
		expect(html).toContain('<td>1</td>');
	});

	it.each([
		['scripts', '<script>alert(1)</script>'],
		['handlers', '<p onclick="alert(1)">x</p>'],
		['images, which could carry data out in their address', '![x](https://evil.example/?secret)'],
		['image tags', '<img src="https://evil.example/">'],
		['frames', '<iframe src="https://evil.example/"></iframe>'],
		['forms', '<form action="https://evil.example/"><input name="password"></form>'],
		['styles', '<p style="position:fixed;inset:0">x</p>'],
		['script links', '[x](javascript:alert(1))'],
		['data links', '[x](data:text/html,hi)'],
		['links to another host without a scheme', '[x](//evil.example/)']
	])('drops %s', (_, text) => {
		expect(renderMarkdown(text)).not.toMatch(/<script|onclick|<img|<iframe|<form|<input|style=|javascript:|data:|evil\.example/);
	});

	it('opens links in a new tab, and shows where they go', () => {
		const html = renderMarkdown('[https://bank.example](https://other.example/a)');
		expect(html).toContain('title="https://other.example/a"');
		expect(html).toContain('target="_blank"');
		expect(html).toContain('noopener');
	});
});
