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

export const GET: APIRoute = ({ props }) =>
	new Response(props.text, { headers: { 'Content-Type': 'text/markdown; charset=utf-8' } });
