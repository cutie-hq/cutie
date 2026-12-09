import type { APIRoute } from 'astro';
import { getCollection } from 'astro:content';
import { mdPath, orderedPages, pageMarkdown } from '../lib/markdown';
import { llmsIntro } from '../lib/llms-intro';

// Every docs page in one file, in sidebar order, each under its own URL.
export const GET: APIRoute = async ({ site }) => {
	const ids = new Set((await getCollection('docs')).map((p) => p.id));
	let out = llmsIntro;
	for (const { pages } of await orderedPages()) {
		for (const p of pages) {
			out += `\n---\n\nSource: ${new URL(mdPath(p.id), site).href}\n\n${pageMarkdown(p, ids)}`;
		}
	}
	return new Response(out, { headers: { 'Content-Type': 'text/plain; charset=utf-8' } });
};
