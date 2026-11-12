// Compound layered layout for the graph view (T-19). Pure: no Svelte and no
// value imports, because it runs in a web worker that does not get Vite's
// SvelteKit plugins.
//
// Lay out inside each epic first (siblings layered by the dependencies
// between them, so parallel work stands in one column), then place the epics
// the same way one level up. Arrows join tickets (or a collapsed epic) and
// never a tray's border; a dependency of an open epic itself joins its
// tray's header, which stands for the epic's ticket. Arrows are routed
// through the gaps between cards.

export const NODE_W = 228;
export const NODE_H = 70;
export const BOX_PAD = 14;
export const BOX_HEAD = 40;
const GAP_X = [72, 48, 44, 40];
const GAP_Y = 12;
/** A tray is at least this wide, so its header keeps room for the title. */
const BOX_MIN_W = 320;

/** One visible ticket, as the main thread hands it to the layout. */
export interface Row {
	n: number;
	/** Parent, when the parent is in the visible set; 0 otherwise. */
	parent: number;
	/** Dependencies on tickets in the visible set. */
	deps: number[];
	/** Still holds dependents back: its status does not satisfy dependencies. */
	open: boolean;
	prio: number;
	/** Has children in the workspace (drawn as an epic even when none are visible). */
	epic: boolean;
}

export interface Opts {
	/** Levels of epics drawn open; deeper ones are collapsed. */
	depth: number;
	/** Per-epic overrides of the depth rule (true = open). */
	override: [number, boolean][];
}

export interface LNode {
	n: number;
	kind: 'node' | 'epic';
	x: number;
	y: number;
	w: number;
	h: number;
	/** A collapsed epic with visible tickets to open into. */
	kids: boolean;
}
export interface LBox {
	n: number;
	depth: number;
	x: number;
	y: number;
	w: number;
	h: number;
	/** x of the dividers between the columns inside the tray. */
	dividers: number[];
}
export interface LEdge {
	key: string;
	from: number;
	to: number;
	/** Every prerequisite behind this arrow is done. */
	satisfied: boolean;
	/** The (prerequisite, dependent) ticket pairs this arrow stands for. */
	pairs: [number, number][];
	/** Flat x,y list: start, waypoints through the gaps, end. */
	pts: number[];
}
export interface Layout {
	nodes: LNode[];
	boxes: LBox[];
	edges: LEdge[];
	w: number;
	h: number;
	/** Every laid-out ticket → the node that draws it (itself, or its collapsed epic). */
	rep: [number, number][];
}

interface Placed {
	n: number;
	kind: 'node' | 'epic' | 'box';
	x: number;
	y: number;
	w: number;
	h: number;
	depth: number;
	kids?: boolean;
	inner?: Group;
}
interface Group {
	w: number;
	h: number;
	items: Placed[];
	cols: { x: number; w: number }[];
}

/** Longest-path layering; a cycle between boxes is broken rather than looping. */
function layers(ids: number[], pred: Map<number, Set<number>>) {
	const memo = new Map<number, number>();
	const visiting = new Set<number>();
	const f = (i: number): number => {
		const m = memo.get(i);
		if (m !== undefined) return m;
		if (visiting.has(i)) return 0;
		visiting.add(i);
		let w = 0;
		for (const j of pred.get(i) ?? []) w = Math.max(w, f(j) + 1);
		visiting.delete(i);
		memo.set(i, w);
		return w;
	};
	for (const i of ids) f(i);
	return memo;
}

export function layout(rows: Row[], o: Opts): Layout {
	const byN = new Map(rows.map((r) => [r.n, r]));
	const kids = new Map<number, number[]>();
	const roots: number[] = [];
	for (const r of rows) {
		if (r.parent && byN.has(r.parent) && r.parent !== r.n) {
			const k = kids.get(r.parent);
			if (k) k.push(r.n);
			else kids.set(r.parent, [r.n]);
		} else roots.push(r.n);
	}
	const override = new Map(o.override);
	const ancestors = (n: number): number[] => {
		const out: number[] = [];
		const seen = new Set([n]);
		let p = byN.get(n)?.parent;
		while (p && byN.has(p) && !seen.has(p)) {
			out.push(p);
			seen.add(p);
			p = byN.get(p)!.parent;
		}
		return out;
	};
	const subtrees = new Map<number, number[]>();
	const subtree = (n: number): number[] => {
		let s = subtrees.get(n);
		if (s) return s;
		s = [n];
		const stack = [...(kids.get(n) ?? [])];
		const seen = new Set([n]);
		while (stack.length) {
			const x = stack.pop()!;
			if (seen.has(x)) continue;
			seen.add(x);
			s.push(x);
			stack.push(...(kids.get(x) ?? []));
		}
		subtrees.set(n, s);
		return s;
	};
	const prio = (n: number) => Math.min(...subtree(n).map((x) => byN.get(x)!.prio));

	const rendered = new Map<number, 'node' | 'epic' | 'box'>();
	const group = (ids: number[], depth: number, path: Set<number>): Group => {
		const set = new Set(ids);
		const items: Placed[] = ids.map((n) => {
			const r = byN.get(n)!;
			const ks = kids.get(n);
			const open = override.get(n) ?? depth + 1 <= o.depth;
			if (!ks?.length || !open || path.has(n)) {
				const kind = r.epic || ks?.length ? 'epic' : 'node';
				rendered.set(n, kind);
				return { n, kind, x: 0, y: 0, w: NODE_W, h: NODE_H, depth, kids: !!ks?.length && !path.has(n) };
			}
			rendered.set(n, 'box');
			const inner = group(ks, depth + 1, new Set([...path, n]));
			const w = Math.max(inner.w + BOX_PAD * 2, BOX_MIN_W);
			return { n, kind: 'box', x: 0, y: 0, w, h: inner.h + BOX_HEAD + BOX_PAD, depth, inner };
		});

		// Sibling-level edges: a dependency anywhere inside item i on anything inside item j.
		const pred = new Map<number, Set<number>>(ids.map((i) => [i, new Set()]));
		for (const i of ids)
			for (const t of subtree(i))
				for (const d of byN.get(t)!.deps) {
					const j = [d, ...ancestors(d)].find((x) => set.has(x));
					if (j !== undefined && j !== i) pred.get(i)!.add(j);
				}
		const level = layers(ids, pred);
		const cols: Placed[][] = [];
		for (const it of items) (cols[level.get(it.n)!] ??= []).push(it);
		// Items with no edge at this level go after connected ones, so structure reads first.
		const linked = new Set<number>();
		for (const [i, ps] of pred) if (ps.size) linked.add(i), ps.forEach((j) => linked.add(j));
		// A layer taller than this wraps into another column: many independent
		// tickets make a wide block, not a tower.
		let area = 0;
		for (const it of items) area += (it.w + 48) * (it.h + GAP_Y);
		const maxH = Math.max(4 * (NODE_H + GAP_Y), Math.sqrt(area / 1.6));

		const cy = new Map<number, number>();
		const out: { x: number; w: number }[] = [];
		const gap = GAP_X[Math.min(depth, GAP_X.length - 1)];
		let x = 0;
		let h = 0;
		for (const col of cols.filter(Boolean)) {
			// Barycentre of the predecessors already placed, then priority, then id.
			const bary = (it: Placed) => {
				let sum = 0;
				let k = 0;
				for (const j of pred.get(it.n)!) {
					const y = cy.get(j);
					if (y !== undefined) (sum += y), k++;
				}
				return k ? sum / k : Infinity;
			};
			const b = new Map(col.map((it) => [it, bary(it)]));
			const loose = (it: Placed) => (linked.has(it.n) || it.kind === 'box' ? 0 : 1);
			col.sort((p, q) => loose(p) - loose(q) || b.get(p)! - b.get(q)! || prio(p.n) - prio(q.n) || p.n - q.n);
			let y = 0;
			let w = 0;
			for (const it of col) {
				if (y > 0 && y + it.h > maxH) {
					out.push({ x, w });
					h = Math.max(h, y - GAP_Y);
					x += w + gap;
					y = 0;
					w = 0;
				}
				// Drop an item level with its prerequisites when there's room, so
				// arrows run flat instead of cutting across the column.
				const by = b.get(it)!;
				if (by !== Infinity) y = Math.max(y, Math.round(by - Math.min(it.h, NODE_H) / 2));
				it.x = x;
				it.y = y;
				cy.set(it.n, y + Math.min(it.h, NODE_H) / 2);
				y += it.h + GAP_Y;
				w = Math.max(w, it.w);
			}
			out.push({ x, w });
			h = Math.max(h, y - GAP_Y);
			x += w + gap;
		}
		return { w: Math.max(0, x - gap), h, items, cols: out };
	};
	const top = group(roots, 0, new Set());

	const nodes: LNode[] = [];
	const boxes: LBox[] = [];
	const flat = (g: Group, ox: number, oy: number) => {
		for (const it of g.items) {
			const x = ox + it.x;
			const y = oy + it.y;
			if (it.kind === 'box') {
				const ix = x + BOX_PAD;
				const cols = it.inner!.cols;
				const dividers = cols.slice(1).map((c, i) => ix + (cols[i].x + cols[i].w + c.x) / 2);
				boxes.push({ n: it.n, depth: it.depth, x, y, w: it.w, h: it.h, dividers });
				flat(it.inner!, ix, y + BOX_HEAD);
			} else nodes.push({ n: it.n, kind: it.kind, x, y, w: it.w, h: it.h, kids: !!it.kids });
		}
	};
	flat(top, 0, 0);

	// Each ticket is drawn by itself, or by the outermost collapsed epic above it.
	const rep = new Map<number, number>();
	for (const r of rows) {
		let to: number | undefined = rendered.get(r.n) === 'node' || rendered.get(r.n) === 'epic' ? r.n : undefined;
		for (const a of ancestors(r.n)) if (rendered.get(a) === 'epic') to = a;
		if (to !== undefined) rep.set(r.n, to);
	}

	// An arrow ends on the card that draws a ticket, or on its open tray's header.
	const head = new Set(boxes.map((b) => b.n));
	const end = (n: number) => rep.get(n) ?? (head.has(n) ? n : undefined);
	const edges = new Map<string, LEdge>();
	for (const r of rows) {
		const b = end(r.n);
		if (b === undefined) continue;
		for (const d of r.deps) {
			const a = end(d);
			if (a === undefined || a === b) continue;
			// A tray and a ticket inside it: containment already shows the tie.
			if ((head.has(a) && ancestors(b).includes(a)) || (head.has(b) && ancestors(a).includes(b))) continue;
			const open = byN.get(d)!.open;
			const key = `${a}>${b}`;
			const e = edges.get(key);
			if (e) {
				e.satisfied &&= !open;
				e.pairs.push([d, r.n]);
			} else edges.set(key, { key, from: a, to: b, satisfied: !open, pairs: [[d, r.n]], pts: [] });
		}
	}
	const list = [...edges.values()];
	route(list, nodes, boxes);
	return { nodes, boxes, edges: list, w: top.w, h: top.h, rep: [...rep] };
}

/**
 * Ports fan out along a card's side, ordered by the other end's height, and
 * an arrow that would cross a card between its ends detours through the
 * nearest gap in that column.
 */
function route(edges: LEdge[], nodes: LNode[], boxes: LBox[]) {
	// A tray's header is the port for the epic's own dependencies, and an
	// obstacle like a card for arrows that pass it (a tray holding either end
	// starts left of the start or ends right of the end, so it never counts).
	const heads = boxes.map((b) => ({ n: b.n, x: b.x, y: b.y, w: b.w, h: BOX_HEAD }));
	const rect = new Map<number, { x: number; y: number; w: number; h: number }>(heads.map((h) => [h.n, h]));
	for (const r of nodes) rect.set(r.n, r);
	const outs = new Map<number, LEdge[]>();
	const ins = new Map<number, LEdge[]>();
	for (const e of edges) {
		(outs.get(e.from) ?? outs.set(e.from, []).get(e.from)!).push(e);
		(ins.get(e.to) ?? ins.set(e.to, []).get(e.to)!).push(e);
	}
	const cy = (n: number) => rect.get(n)!.y + rect.get(n)!.h / 2;
	const port = new Map<string, { y1: number; y2: number }>();
	for (const e of edges) port.set(e.key, { y1: cy(e.from), y2: cy(e.to) });
	const spread = (n: number, list: LEdge[] | undefined, other: (e: LEdge) => number, set: (e: LEdge, y: number) => void) => {
		if (!list || list.length < 2) return;
		const r = rect.get(n)!;
		const s = Math.min(8, (r.h - 20) / (list.length - 1));
		list.sort((a, b) => other(a) - other(b)).forEach((e, i) => set(e, cy(n) + (i - (list.length - 1) / 2) * s));
	};
	for (const [n, list] of outs) spread(n, list, (e) => cy(e.to), (e, y) => (port.get(e.key)!.y1 = y));
	for (const [n, list] of ins) spread(n, list, (e) => cy(e.from), (e, y) => (port.get(e.key)!.y2 = y));

	const byX = [...nodes, ...heads].sort((a, b) => a.x - b.x);
	const PAD = 8;
	for (const e of edges) {
		const a = rect.get(e.from)!;
		const b = rect.get(e.to)!;
		const { y1, y2 } = port.get(e.key)!;
		const x1 = a.x + a.w;
		const x2 = b.x;
		const pts = [x1, y1];
		if (x2 - x1 > NODE_W) {
			// Cards and tray headers fully between the ends, clustered into columns by x.
			const between = byX.filter((r) => r.x > x1 && r.x + r.w < x2 && r !== a && r !== b);
			// A column runs to its widest member's right edge, so a narrow first
			// card can't split it into overlapping columns that route backwards.
			const cols: (typeof between)[] = [];
			let colRight = -Infinity;
			for (const r of between) {
				if (cols.length && r.x < colRight) {
					cols[cols.length - 1].push(r);
					colRight = Math.max(colRight, r.x + r.w);
				} else {
					cols.push([r]);
					colRight = r.x + r.w;
				}
			}
			// Cross each column level, at the straight line's height when it's
			// free or else in the nearest gap; bends happen between columns.
			let px = x1;
			let py = y1;
			for (const col of cols) {
				const left = Math.min(...col.map((r) => r.x)) - 6;
				const right = Math.max(...col.map((r) => r.x + r.w)) + 6;
				const yl = py + ((y2 - py) * ((left + right) / 2 - px)) / (x2 - px);
				let gy = yl;
				if (col.some((r) => yl > r.y - PAD && yl < r.y + r.h + PAD)) {
					// Occupied spans, merged; the gaps are what's between them.
					const ys: number[][] = [];
					for (const [t, bot] of col.map((r) => [r.y, r.y + r.h]).sort((p, q) => p[0] - q[0])) {
						const last = ys[ys.length - 1];
						if (last && t < last[1] + GAP_Y) last[1] = Math.max(last[1], bot);
						else ys.push([t, bot]);
					}
					const gaps = [ys[0][0] - GAP_Y];
					for (let i = 1; i < ys.length; i++) gaps.push((ys[i][0] + ys[i - 1][1]) / 2);
					gaps.push(ys[ys.length - 1][1] + GAP_Y);
					gy = gaps.reduce((best, g) => (Math.abs(g - yl) < Math.abs(best - yl) ? g : best));
				}
				pts.push(left, gy, right, gy);
				px = right;
				py = gy;
			}
		}
		pts.push(x2, y2);
		e.pts = pts;
	}
}

/** Longest chain of open work in the visible set (by ticket count), as `d>t` pairs. */
export function criticalPairs(rows: Row[]): Set<string> {
	const byN = new Map(rows.map((r) => [r.n, r]));
	const memo = new Map<number, { len: number; next?: number }>();
	const visiting = new Set<number>();
	const f = (n: number): { len: number; next?: number } => {
		const m = memo.get(n);
		if (m) return m;
		if (visiting.has(n)) return { len: 0 };
		visiting.add(n);
		let best: { len: number; next?: number } = { len: 1 };
		for (const d of byN.get(n)!.deps) {
			const dr = byN.get(d)!;
			if (!dr.open || dr.epic) continue;
			const r = f(d);
			if (r.len + 1 > best.len) best = { len: r.len + 1, next: d };
		}
		visiting.delete(n);
		memo.set(n, best);
		return best;
	};
	let start: number | undefined;
	let len = 1;
	for (const r of rows) {
		if (!r.open || r.epic) continue;
		const x = f(r.n);
		if (x.len > len) (len = x.len), (start = r.n);
	}
	const out = new Set<string>();
	while (start !== undefined) {
		const next: number | undefined = memo.get(start)?.next;
		if (next !== undefined) out.add(`${next}>${start}`);
		start = next;
	}
	return out;
}

/** SVG path through an edge's points, with horizontal tangents at each. */
export function edgePath(pts: number[]): string {
	// The head sits on the start (the prerequisite): leave it a few px of room.
	let d = `M${pts[0] + 3},${pts[1]}`;
	for (let i = 2; i < pts.length; i += 2) {
		const x0 = i === 2 ? pts[0] + 3 : pts[i - 2];
		const y0 = pts[i - 1];
		const x1 = pts[i];
		const y1 = pts[i + 1];
		const c = x1 - x0 > 24 ? (x1 - x0) / 2 : 80; // a backward hop loops out and in
		d += ` C${x0 + c},${y0} ${x1 - c},${y1} ${x1},${y1}`;
	}
	return d;
}
