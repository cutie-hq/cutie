// Every docs page, as the markdown it is written in. The site serves each one at
// <page>.md (/docs/quickstart/ is also /docs/quickstart.md), and llms.txt and
// llms-full.txt are built from the same text, so an agent reads the source, not
// the rendered HTML.
import { getCollection, type CollectionEntry } from 'astro:content';
import { startHere, guides } from '../sidebar.mjs';

export type Page = CollectionEntry<'docs'>;

/** The docs landing page's id is `docs` (an index drops its name). */
const LANDING = 'docs';
/** The URL path of a page's markdown: docs/guides/cli → /docs/guides/cli.md */
export const mdPath = (id: string) => (id === LANDING ? '/docs/index.md' : `/${id}.md`);
/** The route parameter that makes that path under src/pages/docs/. */
export const mdSlug = (id: string) => (id === LANDING ? 'index' : id.replace(/^docs\//, ''));

/** Pages in the sidebar's order; the ones hidden from it follow their group. */
export async function orderedPages(): Promise<{ section: string; pages: Page[] }[]> {
	const all = await getCollection('docs');
	const byId = new Map(all.map((p) => [p.id, p]));
	const take = (ids: string[]) => ids.map((i) => byId.get(i)).filter((p): p is Page => !!p);
	const rest = (prefix: string, skip: string[] = []) =>
		all
			.filter((p) => p.id.startsWith(prefix) && !skip.includes(p.id))
			.sort((a, b) => (a.data.sidebar.order ?? 999) - (b.data.sidebar.order ?? 999) || a.data.title.localeCompare(b.data.title));
	const oidcProviders = rest('docs/guides/oidc/');
	const sections = [
		{ section: 'Start here', pages: take(startHere) },
		{ section: 'Guides', pages: [...take(guides), ...oidcProviders] },
		{ section: 'Deploy', pages: rest('docs/deploy/') },
		{ section: 'Operate', pages: rest('docs/operations/') },
		{ section: 'Reference', pages: rest('docs/reference/') },
		{ section: 'Develop', pages: rest('docs/develop/') },
		{ section: 'Project', pages: take(['docs/troubleshooting']) }
	];
	const listed = new Set(sections.flatMap((s) => s.pages.map((p) => p.id)));
	const missing = all.filter((p) => !listed.has(p.id) && p.id !== LANDING);
	if (missing.length) throw new Error(`pages missing from llms.txt: ${missing.map((p) => p.id).join(', ')}`);
	return sections;
}

/** The page as plain markdown: the title and description on top, MDX components
 * turned into what they say, and links to other docs pages pointing at their .md. */
export function pageMarkdown(page: Page, ids: Set<string>): string {
	let body = page.body ?? '';
	body = body
		.replace(/^import .*$/gm, '')
		.replace(/<\/?(Tabs|CardGrid)[^>]*>/g, '\n')
		.replace(/<TabItem label="([^"]*)">/g, '\n**$1**\n')
		.replace(/<\/TabItem>/g, '\n')
		.replace(/^[ \t]*<LinkCard title="([^"]*)" href="([^"]*)" description="([^"]*)" \/>[ \t]*$/gm, '- [$1]($2): $3')
		.replace(/^:::(note|tip|caution|danger)(?:\[([^\]]*)\])?\n([\s\S]*?)\n:::$/gm, (_m, type: string, title: string | undefined, text: string) => {
			const head = title ?? type[0].toUpperCase() + type.slice(1);
			return `> **${head}.** ${text.split('\n').join('\n> ')}`;
		})
		.replace(/\n{3,}/g, '\n\n')
		.trim();
	body = rewriteLinks(body, ids);
	const description = page.data.description ? `\n\n> ${page.data.description}` : '';
	return `# ${page.data.title}${description}\n\n${body}\n`;
}

// [text](/docs/guides/cli/#anchor) → [text](/docs/guides/cli.md#anchor), only
// for pages that exist as markdown (the API explorer, for one, stays HTML).
function rewriteLinks(text: string, ids: Set<string>): string {
	return text.replace(/\]\((\/docs\/[^)#\s]*)(#[^)\s]*)?\)/g, (m, path: string, hash = '') => {
		const id = path.replace(/^\//, '').replace(/\/$/, '');
		return ids.has(id) ? `](${mdPath(id)}${hash})` : m;
	});
}
