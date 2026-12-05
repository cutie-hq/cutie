import { board } from '$lib/store.svelte';

/**
 * The epics in the project in view (every project's when all are shown), in
 * tree order: each followed by its sub-epics, with its depth. The FilterBar's
 * and the phone Filters sheet's epic pickers list these.
 */
export function epicTree(): { n: number; depth: number }[] {
	const kids = board.tree.kids;
	const out: { n: number; depth: number }[] = [];
	const visit = (n: number, depth: number) => {
		out.push({ n, depth });
		for (const k of kids.get(n) ?? []) if (kids.has(k) && depth < 8) visit(k, depth + 1);
	};
	const project = board.currentProject;
	const roots = [...kids.keys()].filter((n) => {
		const t = board.tickets.get(n);
		if (project !== null && t?.project !== project) return false;
		const p = t?.parent;
		return !p || !kids.has(p) || (project !== null && board.tickets.get(p)?.project !== project);
	});
	for (const n of roots.sort((a, b) => a - b)) visit(n, 0);
	return out;
}
