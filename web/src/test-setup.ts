import { vi } from 'vitest';
import { FakeEventSource } from './test-helpers.ts';

// jsdom has neither of these.
vi.stubGlobal('EventSource', FakeEventSource);
Element.prototype.scrollIntoView ??= () => {};
window.matchMedia ??= (query) =>
	({ matches: false, media: query, addEventListener: () => {}, removeEventListener: () => {} }) as unknown as MediaQueryList;

// Nor the stylesheet, where hidden text is a box of its own. That's what sets it apart from the words before it in a name.
document.head.insertAdjacentHTML('beforeend', '<style>.sr-only { display: block }</style>');
