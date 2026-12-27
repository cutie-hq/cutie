import type { APIRoute, GetStaticPaths } from 'astro';
import { getCollection } from 'astro:content';
import { mdSlug, pageMarkdown } from '../../lib/markdown';

export const getStaticPaths = (async () => {
	const pages = await getCollection('docs');
	const ids = new Set(pages.map((p) => p.id));
	return pages.map((page) => ({
		params: { slug: mdSlug(page.id) },
		props: { text: pageMarkdown(page, ids) }
	}));
}) satisfies GetStaticPaths;

// An agent often lands on one page from a search or a link, so each one starts
// by naming the index of them all.
export const GET: APIRoute = ({ props, site }) =>
	new Response(`> Documentation index: ${new URL('/llms.txt', site).href} lists every page.\n\n${props.text}`, {
		headers: { 'Content-Type': 'text/markdown; charset=utf-8' }
	});
