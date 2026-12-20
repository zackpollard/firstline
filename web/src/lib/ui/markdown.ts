import DOMPurify from 'dompurify';
import { marked } from 'marked';

/**
 * Markdown to HTML that's safe to insert. The text may come from the responder, who has read logs and
 * alerts that an attacker can write to. So only plain formatting survives: no images or other remote
 * content, which could carry data out in an address, and no styles, forms or raw HTML that does anything.
 */
export function renderMarkdown(text: string): string {
	const html = marked.parse(text, { async: false, gfm: true, breaks: true });
	return purifier.sanitize(html, {
		ALLOWED_TAGS: [
			...['p', 'br', 'hr', 'strong', 'em', 'del', 'code', 'pre', 'blockquote', 'ul', 'ol', 'li', 'a'],
			...['h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'table', 'thead', 'tbody', 'tr', 'th', 'td']
		],
		ALLOWED_ATTR: ['href', 'start', 'align'],
		ALLOWED_URI_REGEXP: /^(?:https?:|mailto:|#|\/(?!\/))/i
	});
}

const purifier = DOMPurify(window);
purifier.addHook('afterSanitizeAttributes', (node) => {
	if (node.nodeName !== 'A' || !node.hasAttribute('href')) return;
	node.setAttribute('rel', 'noopener noreferrer nofollow');
	node.setAttribute('target', '_blank');
	// The visible text may claim another address, so the real one is in the tooltip.
	node.setAttribute('title', node.getAttribute('href') ?? '');
});
