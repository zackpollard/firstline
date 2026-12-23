import adapter from '@sveltejs/adapter-static';
import { sveltekit } from '@sveltejs/kit/vite';
import tailwindcss from '@tailwindcss/vite';
import { svelteTesting } from '@testing-library/svelte/vite';
import { defineConfig } from 'vitest/config';
import { demoApi } from './src/demo/plugin.ts';

export default defineConfig(({ mode }) => ({
	plugins: [
		mode === 'demo' && demoApi(),
		tailwindcss(),
		sveltekit({
			adapter: adapter({ fallback: 'index.html' }),
			paths: { base: '/app', relative: false },
			// The page carries its own policy, because the hash of SvelteKit's start script
			// changes with every build. The server adds frame-ancestors, which a page can't set.
			csp: {
				mode: 'hash',
				directives: {
					'default-src': ['self'],
					'script-src': ['self'],
					'style-src': ['self', 'unsafe-inline'],
					'img-src': ['self', 'data:'],
					'connect-src': ['self'],
					'object-src': ['none'],
					'base-uri': ['none'],
					'form-action': ['self']
				}
			}
		}),
		mode === 'test' && svelteTesting()
	],
	server: {
		proxy: mode === 'demo' ? undefined : { '/api': 'http://localhost:8080' }
	},
	test: {
		environment: 'jsdom',
		environmentOptions: { jsdom: { url: 'http://localhost/app/' } },
		include: ['src/**/*.test.ts'],
		setupFiles: ['src/test-setup.ts'],
		// Slow machines run these too.
		testTimeout: 20_000,
		restoreMocks: true
	}
}));
