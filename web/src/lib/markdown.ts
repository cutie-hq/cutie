// Ticket markdown → sanitised HTML. Loaded on demand (Markdown.svelte imports
// it dynamically), so marked and DOMPurify stay out of the board's bundle.

import { Marked, type TokenizerAndRendererExtension } from 'marked';
import DOMPurify from 'dompurify';
import { fmtId, parseId } from '$lib/ids';

/**
 * `AUTH-123` → a link to that ticket, when it is one the board knows (so
 * "COVID-19" stays text). Not inside code, and not inside another link.
 */
const ticketRef: TokenizerAndRendererExtension = {
	name: 'ticketRef',
	level: 'inline',
	start: (src) => src.match(/(?<![\w-])[A-Za-z][A-Za-z0-9]*-\d/)?.index,
	tokenizer(src, tokens) {
		if (this.lexer.state.inLink) return;
		// start() can't see the character before a run of text ("XAUTH-5"): check the previous token.
		if (/[\w-]$/.test(tokens.at(-1)?.raw ?? '')) return;
		const m = /^[A-Za-z][A-Za-z0-9]*-\d+(?![\w-])/.exec(src);
		const n = m ? parseId(m[0]) : undefined;
		if (m && n) return { type: 'ticketRef', raw: m[0], n };
	},
	renderer: (tok) => `<a href="/tickets/${fmtId(tok.n)}" data-ticket="${tok.n}">${fmtId(tok.n)}</a>`
};

const md = new Marked({ gfm: true, breaks: false, extensions: [ticketRef] });

// Only what markdown itself emits. Any write-scope token writes bodies and comments, so
// no forms, styles, media, or class/id/name/style attributes that could restyle the app.
const ALLOWED_TAGS = [
	'p', 'a', 'em', 'strong', 'del', 'code', 'pre', 'ul', 'ol', 'li', 'blockquote',
	'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'hr', 'br',
	'table', 'thead', 'tbody', 'tr', 'th', 'td', 'input'
];
const ALLOWED_ATTR = ['href', 'title', 'start', 'align', 'type', 'checked', 'disabled'];

DOMPurify.addHook('afterSanitizeAttributes', (node) => {
	// Task-list checkboxes only, and inert.
	if (node.tagName === 'INPUT') {
		if (node.getAttribute('type') !== 'checkbox') node.remove();
		else node.setAttribute('disabled', '');
		return;
	}
	if (node.tagName !== 'A') return;
	const href = node.getAttribute('href') ?? '';
	// data-* is stripped above; a ticket link gets its data-ticket back from its own href.
	const ref = /^\/tickets\/([A-Za-z][A-Za-z0-9]*-[1-9]\d*)$/.exec(href);
	const n = ref ? parseId(ref[1]) : undefined;
	if (n) node.setAttribute('data-ticket', String(n));
	// External links open in a new tab without handing it this window. Resolve the
	// href as the browser will, so //host and /\host count as external too.
	let external = false;
	try {
		const u = new URL(href, location.href);
		external = (u.protocol === 'http:' || u.protocol === 'https:') && u.origin !== location.origin;
	} catch {
		// unparseable but absolute or protocol-relative: treat as external
		external = /^(https?:|\/\/)/i.test(href);
	}
	if (external) {
		node.setAttribute('target', '_blank');
		node.setAttribute('rel', 'noopener noreferrer');
	}
});

/** Render markdown to HTML that is safe to insert: no scripts, handlers or javascript: URLs. */
export function render(src: string): string {
	const html = md.parse(src, { async: false });
	return DOMPurify.sanitize(html, { ALLOWED_TAGS, ALLOWED_ATTR, ALLOW_DATA_ATTR: false });
}
