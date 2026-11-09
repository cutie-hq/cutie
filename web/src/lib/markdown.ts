// Ticket markdown → sanitised HTML. Loaded on demand (Markdown.svelte imports
// it dynamically), so marked and DOMPurify stay out of the board's bundle.

import { Marked, type TokenizerAndRendererExtension } from 'marked';
import DOMPurify from 'dompurify';

/** `T-123` → a link to that ticket (not inside code, and not inside another link). */
const ticketRef: TokenizerAndRendererExtension = {
	name: 'ticketRef',
	level: 'inline',
	start: (src) => src.match(/(?<![\w-])T-\d/)?.index,
	tokenizer(src) {
		if (this.lexer.state.inLink) return;
		const m = /^T-(\d+)(?![\w-])/.exec(src);
		if (m && Number(m[1]) > 0) return { type: 'ticketRef', raw: m[0], n: Number(m[1]) };
	},
	renderer: (tok) => `<a href="/tickets/T-${tok.n}" data-ticket="${tok.n}">T-${tok.n}</a>`
};

const md = new Marked({ gfm: true, breaks: false, extensions: [ticketRef] });

// External links open in a new tab without handing it this window.
DOMPurify.addHook('afterSanitizeAttributes', (node) => {
	if (node.tagName !== 'A') return;
	const href = node.getAttribute('href') ?? '';
	if (/^https?:\/\//i.test(href)) {
		let external = true;
		try {
			external = new URL(href).origin !== location.origin;
		} catch {
			// unparseable: treat as external
		}
		if (external) {
			node.setAttribute('target', '_blank');
			node.setAttribute('rel', 'noopener noreferrer');
		}
	}
});

/** Render markdown to HTML that is safe to insert: no scripts, handlers or javascript: URLs. */
export function render(src: string): string {
	const html = md.parse(src, { async: false });
	return DOMPurify.sanitize(html, { USE_PROFILES: { html: true } });
}
