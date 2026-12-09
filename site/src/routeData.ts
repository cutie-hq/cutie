import { defineRouteMiddleware } from '@astrojs/starlight/route-data';

// With trailingSlash: 'always', Starlight gives every internal sidebar link a
// trailing slash, so the sidebar's /llms.txt became /llms.txt/, which is a 404.
// Files keep their own path: put the slash back off them, in the sidebar and in
// the previous/next links built from it.
const FILES = new Set(['/llms.txt/']);
const unslash = (href: string) => (FILES.has(href) ? href.slice(0, -1) : href);

type Entry = { type: 'link'; href: string } | { type: 'group'; entries: Entry[] };
function fix(entries: Entry[]) {
	for (const e of entries) {
		if (e.type === 'link') e.href = unslash(e.href);
		else fix(e.entries);
	}
}

export const onRequest = defineRouteMiddleware((context) => {
	const route = context.locals.starlightRoute;
	fix(route.sidebar as Entry[]);
	for (const link of [route.pagination.prev, route.pagination.next]) if (link) link.href = unslash(link.href);
});
