<script lang="ts">
	// The graph view (T-19): tickets as cards, depends_on as arrows, parent
	// as nested trays. Built from the board store (the filter bar applies),
	// laid out in a worker, read-only.
	import { onDestroy, onMount, untrack } from 'svelte';
	import { board } from '$lib/store.svelte';
	import { statusLabel, type Status } from '$lib/types';
	import { graph } from '$lib/graph/state.svelte';
	import { LayoutClient } from '$lib/graph/client';
	import { criticalPairs, edgePath, type LBox, type LNode, type Layout, type Row } from '$lib/graph/layout';
	import GraphNode from './GraphNode.svelte';
	import TicketId from '../TicketId.svelte';
	import GraphTray from './GraphTray.svelte';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Plus from '@lucide/svelte/icons/plus';
	import Minus from '@lucide/svelte/icons/minus';
	import Scan from '@lucide/svelte/icons/scan';

	/** Most tickets drawn at once; past it, the most urgent in claim order. */
	const CAP = 800;
	const EMPTY: Layout = { nodes: [], boxes: [], edges: [], w: 0, h: 0, rep: [] };

	// ── the visible set, handed to the worker ──────────────────────────────

	let rows: Row[] = [];
	/** Other projects' tickets drawn as stub cards (see buildRows). */
	let stubs = $state.raw(new Set<number>());
	let total = $state(0);
	let drawn = $state(0);
	let laidOut = $state(false);
	let lastSig = '';
	let timer: ReturnType<typeof setTimeout> | undefined;
	let lastRun = 0;
	let refit = true;

	/** The focused ticket's subtree and everything up and down its dependency chain. */
	function focusSet(n: number): Set<number> | null {
		if (!board.tickets.has(n)) return null;
		const seed = board.descendants(n);
		const out = new Set(seed);
		const walk = (next: (x: number) => number[]) => {
			const stack = [...seed];
			const seen = new Set(seed);
			while (stack.length) {
				for (const y of next(stack.pop()!)) {
					if (seen.has(y)) continue;
					seen.add(y);
					out.add(y);
					stack.push(y);
				}
			}
		};
		walk((x) => board.tickets.get(x)?.depends_on ?? []);
		walk((x) => board.dependents(x));
		return out;
	}

	/** The backlog: todo statuses ahead of the workspace's ready status, in status order. */
	const backlog = $derived.by(() => {
		const out: Status[] = [];
		for (const s of board.ordered) {
			if (s.id === board.readyStatusId) return out;
			if (s.category === 'todo') out.push(s);
		}
		return []; // no ready status: no backlog
	});
	const backlogIds = $derived(new Set(backlog.map((s) => s.id)));

	function buildRows(): Row[] {
		const focus = graph.focus !== null ? focusSet(graph.focus) : null;
		let ids: number[] = [];
		for (const [sid, list] of board.columns) {
			const cat = board.statusById.get(sid)?.category;
			if (!graph.showDone && (cat === 'done' || cat === 'cancelled')) continue;
			if (!graph.showBacklog && backlogIds.has(sid)) continue;
			for (const n of list) if (!focus || focus.has(n)) ids.push(n);
		}
		total = ids.length;
		if (ids.length > CAP) {
			// Claim order: open work first (done work is never claimed), then priority, then age.
			const p = (n: number) => board.tickets.get(n)!.priority;
			const c = (n: number) => {
				const cat = board.statusById.get(board.tickets.get(n)!.status_id)?.category;
				return cat === 'done' || cat === 'cancelled' ? 1 : 0;
			};
			ids = ids.sort((a, b) => c(a) - c(b) || p(a) - p(b) || a - b).slice(0, CAP);
		}
		drawn = ids.length;
		// Epics above a visible ticket are drawn as its trays, filtered or not.
		const shown = new Set(ids);
		for (const n of ids) for (const a of board.ancestors(n)) shown.add(a);
		// With one project in view, a dependency on another project's ticket
		// would vanish with the filter: draw that ticket as a stub card, one
		// hop out (its own edges and children stay off the canvas). Done work
		// follows "show done", as it does in the project.
		const out = new Set<number>();
		const project = board.currentProject;
		if (project !== null) {
			const stub = (x: number) => {
				const t = board.tickets.get(x);
				if (!t || t.project === project || shown.has(x)) return false;
				const cat = board.statusById.get(t.status_id)?.category;
				return graph.showDone || (cat !== 'done' && cat !== 'cancelled');
			};
			for (const n of ids) {
				for (const d of board.tickets.get(n)!.depends_on ?? []) if (stub(d)) out.add(d);
				for (const x of board.dependents(n)) if (stub(x)) out.add(x);
			}
		}
		stubs = out;
		return [...shown, ...out].map((n) => {
			const t = board.tickets.get(n)!;
			const isStub = out.has(n);
			return {
				n,
				parent: !isStub && t.parent && shown.has(t.parent) ? t.parent : 0,
				deps: (t.depends_on ?? []).filter((d) => (isStub ? shown.has(d) : shown.has(d) || out.has(d))),
				open: !board.satisfies(t.status_id),
				prio: t.priority,
				epic: !isStub && board.isEpic(n)
			};
		});
	}

	/** At most one layout request every 300 ms; the worker answers the latest. */
	function schedule() {
		if (timer) return;
		timer = setTimeout(run, Math.max(0, 300 - (performance.now() - lastRun)));
	}
	function run() {
		timer = undefined;
		lastRun = performance.now();
		untrack(() => {
			rows = buildRows();
			// Open levels count from the epic in scope, so a nested epic opens too.
			const scope = board.epicFilter;
			const below = scope !== null && board.tickets.has(scope) ? board.ancestors(scope).length : 0;
			const opts = { depth: graph.depth + below, override: [...graph.override] };
			// Only structure moves cards: a lease or status-name change re-renders, it doesn't re-lay out.
			const sig = rows.map((r) => `${r.n},${r.parent},${r.deps.join('.')},${+r.open},${r.prio},${+r.epic}`).join(';') + JSON.stringify(opts);
			if (sig === lastSig) return;
			lastSig = sig;
			if (!rows.length) {
				onLayout(EMPTY);
				return;
			}
			client?.request(rows, opts);
		});
	}

	$effect(() => {
		void board.columns;
		void graph.showDone;
		void graph.showBacklog;
		void backlogIds;
		void graph.focus;
		void graph.depth;
		void graph.override;
		void board.currentProject;
		schedule();
	});
	// A new subset (an epic chosen, a chain focused) is framed afresh.
	$effect(() => {
		void board.epicFilter;
		void graph.focus;
		refit = true;
	});

	let client: LayoutClient | undefined;
	let layoutMs = $state(0);
	onMount(() => {
		graph.mounted = true;
		client = new LayoutClient((l, ms) => {
			layoutMs = ms;
			onLayout(l);
		});
		schedule();
	});
	onDestroy(() => {
		graph.mounted = false;
		client?.destroy();
		clearTimeout(timer);
		cancelAnimationFrame(raf);
	});

	// ── layout → screen, tweened so a reflow reads as movement ─────────────

	let target = $state.raw<Layout>(EMPTY);
	let shown = $state.raw<Layout>(EMPTY);
	let rep = $state.raw(new Map<number, number>());
	let crit = $state.raw(new Set<string>());
	let raf = 0;
	const reduce = typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches;

	function onLayout(l: Layout) {
		target = l;
		rep = new Map(l.rep);
		graph.open = new Set(l.boxes.map((b) => b.n));
		graph.expandable = new Set([...graph.open, ...l.nodes.filter((r) => r.kids).map((r) => r.n)]);
		crit = graph.critical ? criticalPairs(rows) : new Set();
		laidOut = true;
		tweenTo(l);
		if (refit && vw) {
			refit = false;
			fit();
		}
	}
	$effect(() => {
		const on = graph.critical;
		untrack(() => (crit = on ? criticalPairs(rows) : new Set()));
	});

	function tweenTo(to: Layout) {
		cancelAnimationFrame(raf);
		const fromN = new Map(shown.nodes.map((r) => [r.n, r]));
		const fromB = new Map(shown.boxes.map((r) => [r.n, r]));
		if (reduce || !shown.nodes.length) return void (shown = to);
		// Arrow ends: cards, and tray headers for an open epic's own dependencies.
		const fromE = new Map<number, LNode | LBox>([...fromB, ...fromN]);
		const toE = new Map<number, LNode | LBox>([...to.boxes, ...to.nodes].map((r) => [r.n, r]));
		const t0 = performance.now();
		const lerp = <R extends LNode | LBox>(f: R | undefined, r: R, k: number): R =>
			f ? { ...r, x: f.x + (r.x - f.x) * k, y: f.y + (r.y - f.y) * k, w: f.w + (r.w - f.w) * k, h: f.h + (r.h - f.h) * k } : r;
		const frame = (now: number) => {
			const p = Math.min(1, (now - t0) / 280);
			const k = 1 - Math.pow(1 - p, 3);
			const off = (n: number) => {
				const f = fromE.get(n);
				const r = toE.get(n)!;
				return f ? [(f.x - r.x) * (1 - k), (f.y - r.y) * (1 - k)] : [0, 0];
			};
			shown = {
				...to,
				nodes: to.nodes.map((r) => lerp(fromN.get(r.n), r, k)),
				boxes: to.boxes.map((r) => lerp(fromB.get(r.n), r, k)),
				// Arrows ride along: each point moves with a blend of its two ends.
				edges: to.edges.map((e) => {
					const [fx, fy] = off(e.from);
					const [tx, ty] = off(e.to);
					const m = e.pts.length / 2 - 1;
					return { ...e, pts: e.pts.map((v, i) => { const s = Math.floor(i / 2) / m; return v + (i % 2 ? fy + (ty - fy) * s : fx + (tx - fx) * s); }) };
				})
			};
			if (p < 1) raf = requestAnimationFrame(frame);
		};
		raf = requestAnimationFrame(frame);
	}

	// ── trace: what the active ticket waits on (--trace) and what waits on it (ink) ──

	let hovered = $state<number | null>(null);
	const active = $derived(hovered ?? board.selected);
	const trace = $derived.by(() => {
		void board.rev;
		const a = active;
		// Drawn: a card (or inside a collapsed one), or an open tray.
		const drawn = (x: number) => rep.has(x) || graph.open.has(x);
		if (a === null || !drawn(a)) return null;
		return untrack(() => {
			const self = new Set(board.descendants(a).filter(drawn));
			const bfs = (next: (x: number) => number[]) => {
				const out = new Set<number>();
				const stack = [...self];
				while (stack.length)
					for (const y of next(stack.pop()!)) if (drawn(y) && !out.has(y) && !self.has(y)) out.add(y), stack.push(y);
				return out;
			};
			const up = bfs((x) => board.tickets.get(x)?.depends_on ?? []);
			const down = bfs((x) => board.dependents(x));
			const reps = (s: Set<number>) => new Set([...s].flatMap((x) => rep.get(x) ?? []));
			return { self, up, down, selfR: reps(self), upR: reps(up), downR: reps(down) };
		});
	});
	function nodeTrace(n: number): 'up' | 'down' | 'self' | null {
		if (!trace) return null;
		if (trace.selfR.has(n)) return 'self';
		if (trace.upR.has(n)) return 'up';
		if (trace.downR.has(n)) return 'down';
		return null;
	}
	function edgeTrace(pairs: [number, number][]): 'up' | 'down' | null {
		if (!trace) return null;
		for (const [d, t] of pairs) {
			if (trace.up.has(d) && (trace.up.has(t) || trace.self.has(t))) return 'up';
			if (trace.down.has(t) && (trace.down.has(d) || trace.self.has(d))) return 'down';
		}
		return null;
	}

	// ── pan, zoom and culling ──────────────────────────────────────────────

	let vw = $state(0);
	let vh = $state(0);
	let canvas = $state<HTMLElement | null>(null);
	let view = $state({ x: 24, y: 24, k: 1 });

	/** Right edge of the free canvas: the ticket panel covers the rest. */
	function freeRight() {
		const panel = document.querySelector('aside[aria-label$=" details"]');
		const c = canvas?.getBoundingClientRect();
		if (!panel || !c) return vw;
		return Math.min(vw, panel.getBoundingClientRect().left - c.left);
	}
	function fit() {
		const pad = 32;
		const w = freeRight();
		const k = Math.min(1, (w - pad * 2) / Math.max(1, target.w), (vh - pad * 2) / Math.max(1, target.h));
		// Never below a readable size: a big graph scrolls; an epic or a filter narrows it.
		const kk = Math.max(0.8, k);
		view = { k: kk, x: Math.max(pad, (w - target.w * kk) / 2), y: pad };
	}
	$effect(() => {
		if (vw && vh && laidOut && refit) untrack(() => ((refit = false), fit()));
	});
	function zoomAt(f: number, cx: number, cy: number) {
		const k = Math.min(2, Math.max(0.2, view.k * f));
		view = { k, x: cx - ((cx - view.x) * k) / view.k, y: cy - ((cy - view.y) * k) / view.k };
	}
	function onwheel(e: WheelEvent) {
		e.preventDefault();
		const r = (e.currentTarget as HTMLElement).getBoundingClientRect();
		// A pinch sends small deltas, a mouse notch ~100 (or 3 lines): cap a notch at ~10%.
		const dy = Math.max(-10, Math.min(10, e.deltaY * (e.deltaMode === 1 ? 16 : 1)));
		if (e.ctrlKey || e.metaKey) zoomAt(Math.exp(-dy * 0.01), e.clientX - r.left, e.clientY - r.top);
		else view = { ...view, x: view.x - e.deltaX, y: view.y - e.deltaY };
	}
	let drag = $state<{ x: number; y: number; vx: number; vy: number; moved: boolean } | null>(null);
	function ondown(e: PointerEvent) {
		if (e.button !== 0) return;
		(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
		drag = { x: e.clientX, y: e.clientY, vx: view.x, vy: view.y, moved: false };
	}
	function onmove(e: PointerEvent) {
		if (!drag) return;
		const dx = e.clientX - drag.x;
		const dy = e.clientY - drag.y;
		if (Math.abs(dx) + Math.abs(dy) > 3) drag.moved = true;
		view = { ...view, x: drag.vx + dx, y: drag.vy + dy };
	}
	function onup() {
		if (drag && !drag.moved) board.selected = null;
		drag = null;
	}

	/**
	 * The culling window, in layout coordinates: the screen plus a wide margin.
	 * It moves only when the screen nears its edge, so panning re-culls (and
	 * re-renders the card list) a few times a second at most, not every frame.
	 */
	let cull = $state({ x0: 0, y0: 0, x1: 0, y1: 0 });
	$effect(() => {
		const k = view.k;
		const s = { x0: -view.x / k, y0: -view.y / k, x1: (vw - view.x) / k, y1: (vh - view.y) / k };
		const m = 300 / k;
		const c = untrack(() => cull);
		if (s.x0 - m / 2 < c.x0 || s.y0 - m / 2 < c.y0 || s.x1 + m / 2 > c.x1 || s.y1 + m / 2 > c.y1 || c.x1 - c.x0 > (s.x1 - s.x0) + 4 * m)
			cull = { x0: s.x0 - m, y0: s.y0 - m, x1: s.x1 + m, y1: s.y1 + m };
	});
	const inView = (r: { x: number; y: number; w: number; h: number }) => r.x < cull.x1 && r.x + r.w > cull.x0 && r.y < cull.y1 && r.y + r.h > cull.y0;
	const nodes = $derived(shown.nodes.filter(inView));
	const boxes = $derived(shown.boxes.filter(inView));
	// Paths are built when the layout or the trace changes, never per pan frame.
	const allPaths = $derived(
		shown.edges.map((e) => {
			let x0 = Infinity, y0 = Infinity, x1 = -Infinity, y1 = -Infinity;
			for (let i = 0; i < e.pts.length; i += 2) {
				x0 = Math.min(x0, e.pts[i]);
				x1 = Math.max(x1, e.pts[i]);
				y0 = Math.min(y0, e.pts[i + 1]);
				y1 = Math.max(y1, e.pts[i + 1]);
			}
			return {
				key: e.key,
				d: edgePath(e.pts),
				sat: e.satisfied,
				tr: edgeTrace(e.pairs),
				crit: e.pairs.some(([d, t]) => crit.has(`${d}>${t}`)),
				box: { x: x0 - 80, y: y0, w: x1 - x0 + 160, h: y1 - y0 }
			};
		})
	);
	const paths = $derived(allPaths.filter((p) => inView(p.box)));

	// ── selection: reveal a ticket picked elsewhere, keep it clear of the panel ──

	$effect(() => {
		const n = board.selected;
		if (n === null || !laidOut) return;
		untrack(() => {
			// Drawn, but inside a collapsed epic: open the epics above it.
			const r = rep.get(n);
			if (r !== undefined && r !== n) {
				const anc = board.ancestors(n).filter((a) => rep.has(a) || graph.open.has(a));
				if (anc.length) graph.reveal(anc);
			}
			setTimeout(() => {
				const box = target.nodes.find((x) => x.n === n) ?? target.boxes.find((x) => x.n === n);
				if (!box) return;
				const right = freeRight() - 24;
				const sx = view.x + box.x * view.k;
				const ex = view.x + (box.x + Math.min(box.w, 600)) * view.k;
				const sy = view.y + box.y * view.k;
				let dx = 0;
				let dy = 0;
				if (ex > right) dx = right - ex;
				if (sx + dx < 24) dx = 24 - sx;
				if (sy < 24 || sy > vh - 120) dy = vh / 3 - sy;
				if (dx || dy) view = { ...view, x: view.x + dx, y: view.y + dy };
			}, 420);
		});
	});

	/** Ways out of an empty graph, joined as "a, b or c". */
	const emptyActions = $derived(
		[
			!graph.showBacklog && backlog.length > 0 && { label: 'show the backlog', run: () => graph.setBacklog(true) },
			!graph.showDone && { label: 'show done work', run: () => graph.setDone(true) },
			board.filtering && { label: 'clear the filters', run: () => board.clearFilters() }
		].filter((a) => !!a)
	);

	const chip =
		'inline-flex h-8 items-center gap-1.5 rounded-md border border-hairline bg-surface px-2.5 text-[12.5px] text-muted-ink hover:text-ink data-[on=true]:border-ink/40 data-[on=true]:text-ink';
</script>

<div class="flex h-full flex-col">
	<div class="flex shrink-0 flex-wrap items-center gap-1.5 px-4 pb-2">
		<div class="inline-flex h-8 items-center rounded-md border border-hairline bg-surface p-0.5 pl-2 brut:p-0 brut:pl-2" role="group" aria-label="Epic levels shown open">
			<span class="mr-1 text-[12.5px] text-muted-ink">Open levels</span>
			{#each [1, 2, 3] as d (d)}
				<button
					class="inline-flex h-full min-w-7 items-center justify-center rounded px-1.5 text-[12px] text-muted-ink hover:text-ink"
					class:!bg-ink={graph.depth === d}
					class:!text-surface={graph.depth === d}
					aria-pressed={graph.depth === d}
					onclick={() => graph.setDepth(d)}>{d}</button
				>
			{/each}
		</div>
		<button class={chip} data-on={graph.showDone} aria-pressed={graph.showDone} onclick={() => graph.setDone(!graph.showDone)}>
			<Check class="size-3.5 {graph.showDone ? '' : 'opacity-30'}" /> Show done
		</button>
		{#if backlog.length}
			<button class={chip} data-on={graph.showBacklog} aria-pressed={graph.showBacklog} onclick={() => graph.setBacklog(!graph.showBacklog)} title="Todo statuses before the ready status: {backlog.map(statusLabel).join(', ')}">
				<Check class="size-3.5 {graph.showBacklog ? '' : 'opacity-30'}" /> Show backlog
			</button>
		{/if}
		<button class={chip} data-on={graph.critical} aria-pressed={graph.critical} onclick={() => graph.setCritical(!graph.critical)} title="The longest chain of open work">
			<Check class="size-3.5 {graph.critical ? '' : 'opacity-30'}" /> Longest chain
		</button>
		{#if graph.focus !== null}
			<span class="inline-flex h-8 items-center gap-1 rounded-md border border-ink/40 bg-surface pr-1 pl-2.5 text-[12.5px]">
				Chain of <TicketId n={graph.focus} />
				<button class="rounded p-1 text-muted-ink hover:text-ink" onclick={() => (graph.focus = null)} aria-label="Show everything again"><X class="size-3.5" /></button>
			</span>
		{/if}
		{#if total > drawn}
			<span class="text-[12.5px] text-muted-ink">
				Showing the <span class="tnum">{drawn.toLocaleString()}</span> most urgent of <span class="tnum">{total.toLocaleString()}</span>. Pick an epic, search or filter to see the rest.
			</span>
		{/if}
		<div class="ml-auto inline-flex h-8 items-center rounded-md border border-hairline bg-surface p-0.5" role="group" aria-label="Zoom">
			<button class="inline-flex size-7 items-center justify-center rounded text-muted-ink hover:text-ink" onclick={() => zoomAt(1 / 1.2, vw / 2, vh / 2)} aria-label="Zoom out"><Minus class="size-3.5" /></button>
			<span class="tnum w-10 text-center text-[12px] text-muted-ink" title="Layout took {layoutMs.toFixed(0)} ms">{Math.round(view.k * 100)}%</span>
			<button class="inline-flex size-7 items-center justify-center rounded text-muted-ink hover:text-ink" onclick={() => zoomAt(1.2, vw / 2, vh / 2)} aria-label="Zoom in"><Plus class="size-3.5" /></button>
			<button class="inline-flex size-7 items-center justify-center rounded text-muted-ink hover:text-ink" onclick={fit} aria-label="Fit to screen" title="Fit to screen"><Scan class="size-3.5" /></button>
		</div>
	</div>

	<!-- Focus (tab, find) can scroll this clipped box; turn that into a pan. -->
	<div
		class="relative min-h-0 flex-1 overflow-hidden border-t border-hairline"
		onscroll={(e) => {
			const el = e.currentTarget;
			view = { ...view, x: view.x - el.scrollLeft, y: view.y - el.scrollTop };
			el.scrollLeft = el.scrollTop = 0;
		}}
	>
		<!-- svelte-ignore a11y_no_static_element_interactions -->
		<div
			bind:this={canvas}
			class="canvas absolute inset-0 touch-none select-none"
			class:cursor-grabbing={drag !== null}
			bind:clientWidth={vw}
			bind:clientHeight={vh}
			{onwheel}
			onpointerdown={ondown}
			onpointermove={onmove}
			onpointerup={onup}
			onpointercancel={() => (drag = null)}
		>
			<div class="absolute top-0 left-0 origin-top-left" style:transform="translate({view.x}px, {view.y}px) scale({view.k})">
				{#each boxes as b (b.n)}
					<GraphTray {b} lit={!!trace && (trace.self.has(b.n) || trace.up.has(b.n) || trace.down.has(b.n))} onhover={(n) => (hovered = n)} ontoggle={(n) => graph.toggle(n)} />
				{/each}

				<svg class="pointer-events-none absolute top-0 left-0 overflow-visible" width="1" height="1" aria-hidden="true">
					<defs>
						{#each [['m-open', 'var(--muted-ink)'], ['m-sat', 'var(--hairline)'], ['m-up', 'var(--trace)'], ['m-down', 'var(--ink)']] as [id, c] (id)}
							<marker {id} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
								<path d="M0,0.5 L8,4 L0,7.5 z" fill={c} />
							</marker>
						{/each}
					</defs>
					{#each paths as p (p.key)}
						<path
							d={p.d}
							class="edge"
							class:sat={p.sat}
							class:crit={p.crit}
							class:dim={trace !== null && p.tr === null}
							marker-start="url(#{p.crit ? 'm-down' : p.sat ? 'm-sat' : 'm-open'})"
						/>
					{/each}
				</svg>

				{#each nodes as r (r.n)}
					{@const tr = nodeTrace(r.n)}
					<GraphNode {r} stub={stubs.has(r.n)} trace={tr} dim={trace !== null && tr === null} onhover={(n) => (hovered = n)} ontoggle={(n) => graph.toggle(n)} />
				{/each}

				<!-- The traced chain lifts above dimmed cards (lit cards sit above it) so it never vanishes behind one. -->
				{#if trace}
					<svg class="pointer-events-none absolute top-0 left-0 z-[1] overflow-visible" width="1" height="1" aria-hidden="true">
						{#each paths.filter((p) => p.tr) as p (p.key)}
							<path d={p.d} class="halo" />
							<path d={p.d} class="edge" data-trace={p.tr} marker-start="url(#{p.tr === 'up' ? 'm-up' : 'm-down'})" />
						{/each}
					</svg>
				{/if}
			</div>

			{#if laidOut && !shown.nodes.length && !shown.boxes.length}
				<div class="absolute inset-0 flex items-center justify-center p-6 text-center">
					<p class="text-muted-ink">
						<!-- Each link stops pointerdown, or the canvas captures the pointer and swallows its click. -->
						Nothing open to show.
						{#each emptyActions as a, i (a.label)}
							{#if i}{i === emptyActions.length - 1 ? ' or ' : ', '}{/if}<button
								class="font-medium text-signal hover:underline"
								onpointerdown={(e) => e.stopPropagation()}
								onclick={a.run}
								>{i ? a.label : a.label[0].toUpperCase() + a.label.slice(1)}</button
							>
						{/each}
					</p>
				</div>
			{/if}
		</div>

		<div class="pointer-events-none absolute bottom-3 left-3 hidden flex-wrap items-center gap-x-4 gap-y-1 rounded-md border border-hairline bg-surface/90 px-3 py-2 text-[11.5px] text-muted-ink backdrop-blur sm:flex">
			<span class="flex items-center gap-1.5"><svg width="26" height="8" aria-hidden="true"><path d="M6,4 H26" stroke="var(--muted-ink)" stroke-width="1.4" /><path d="M7,0.5 L0,4 L7,7.5z" fill="var(--muted-ink)" /></svg>waits on</span>
			{#if graph.showDone || shown.edges.some((e) => e.satisfied)}<span class="flex items-center gap-1.5" title="The prerequisite is done, or in a status that unblocks dependents"><svg width="26" height="8" aria-hidden="true"><path d="M6,4 H26" stroke="var(--muted-ink)" stroke-width="1.2" stroke-dasharray="3 3" opacity=".6" /><path d="M7,0.5 L0,4 L7,7.5z" fill="var(--hairline)" /></svg>met</span>{/if}
			<span class="flex items-center gap-1.5"><span class="h-3 w-5 rounded-[3px] border border-dashed border-muted-ink/60"></span>waiting</span>
			<span class="flex items-center gap-1.5"><span class="tray-swatch h-3 w-5 rounded-[3px]"></span>epic</span>
			<span class="text-muted-ink/80">Hover a card to trace its chain. Drag to pan, ctrl+scroll to zoom.</span>
		</div>
	</div>
</div>

<style>
	.canvas {
		cursor: grab;
		background: var(--ground);
	}
	.tray-swatch {
		border: 1px solid var(--hairline);
		background: color-mix(in srgb, var(--ink) 7%, var(--ground));
	}
	.edge {
		fill: none;
		stroke: var(--muted-ink);
		stroke-width: 1.4;
		opacity: 0.7;
		transition: opacity 140ms ease;
	}
	.edge.sat {
		stroke-dasharray: 3 3;
		opacity: 0.45;
	}
	.edge.crit {
		stroke: var(--ink);
		stroke-width: 2.4;
		opacity: 1;
	}
	.edge[data-trace='up'] {
		stroke: var(--trace);
		stroke-width: 2.2;
		opacity: 1;
	}
	.edge[data-trace='down'] {
		stroke: var(--ink);
		stroke-width: 1.8;
		opacity: 1;
	}
	.halo {
		fill: none;
		stroke: var(--ground);
		stroke-width: 6;
		stroke-linecap: round;
		opacity: 0.9;
	}
	.edge.dim {
		opacity: 0.12;
	}
</style>
