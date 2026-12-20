import { vi } from 'vitest';
import { FakeEventSource } from './test-helpers.ts';

// jsdom has neither of these.
vi.stubGlobal('EventSource', FakeEventSource);
Element.prototype.scrollIntoView ??= () => {};
window.matchMedia ??= (query) =>
	({ matches: false, media: query, addEventListener: () => {}, removeEventListener: () => {} }) as unknown as MediaQueryList;
