import type { APIRoute } from 'astro';
import { mdPath, orderedPages } from '../lib/markdown';
import { llmsIntro } from '../lib/llms-intro';

// https://llmstxt.org: an index of the site for a model, one markdown link per page.
export const GET: APIRoute = async ({ site }) => {
	const abs = (p: string) => new URL(p, site).href;
	let out = llmsIntro;
	for (const { section, pages } of await orderedPages()) {
		out += `\n## ${section}\n\n`;
		for (const p of pages) {
			const desc = p.data.description ? `: ${p.data.description}` : '';
			out += `- [${p.data.title}](${abs(mdPath(p.id))})${desc}\n`;
		}
	}
	out += `\n## Optional\n\n`;
	out += `- [All pages in one file](${abs('/llms-full.txt')}): the whole documentation as markdown\n`;
	out += `- [Source code](https://github.com/cutie-hq/cutie): the Go server and CLI, web UI, skills and this site\n`;
	out += `- [Design document](https://github.com/cutie-hq/cutie/blob/main/docs/design.md): every design decision, including the ones made during the build\n`;
	out += `- [OpenAPI document](https://github.com/cutie-hq/cutie/blob/main/docs/openapi.json): the HTTP API; every server also serves it at /v1/openapi.json\n`;
	return new Response(out, { headers: { 'Content-Type': 'text/plain; charset=utf-8' } });
};
