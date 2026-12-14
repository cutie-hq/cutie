// The Agent View's arcade motion (T-187). Each applied batch is diffed
// against the last: where every block was (the belt, a desk's well, or not
// shown) and where it is now. Each difference is one move with its own
// stepped animation: a claim drops off the belt and squashes as it lands, a
// hold hops to the next well in an arc, a completion flashes lime and rises,
// a hand-off to another open status (no hold) lifts off plainly, a release
// falls back to the belt (a lapse flashes orange first), and a new ready
// ticket drops onto the belt. A desk whose score rises (a stage reported
// passed on a ticket in view, T-203) pops a "+1" above it and its number
// ticks; one that falls (an outcome deleted, a ticket leaving the view)
// just updates. Desks never move: they hold
// their place (model.ts), so a new agent's desk just appears. A change of
// view (a filter, the project, the belt's width) is not a move: that batch
// snaps.
//
// Rules: only `transform` and `opacity` animate; movement is quantised with
// steps(), never eased (but see Classic, below); at most MAX_LIVE
// animations run at once (a move over budget snaps); a batch of more than
// MAX_BATCH moves snaps entirely; prefers-reduced-motion turns all of it off.
//
// Classic glides instead: the same moves, durations and budget, eased out
// rather than stepped, with smooth arcs, fading flashes (a completion in
// `--live`, not lime) and a rounded "+1". The theme is read as each batch
// starts to play, so a switch applies from the next move.
//
// `before` runs before the DOM updates: it reads where the movers are and
// clones what is about to leave. The function it returns runs after the
// update: it reads where they landed, then starts every animation. Reads
// always come before writes, so layout is computed once per batch.
import { board } from '$lib/store.svelte';
import type { Floor } from './model';

export type Place = { at: 'belt'; i: number } | { at: 'well'; desk: string; status: number };
type Kind = 'claim' | 'hop' | 'complete' | 'handoff' | 'release' | 'lapse' | 'ready';

/** Animations running at once, at most: more snap. */
export const MAX_LIVE = 16;
/** Moves in one batch, at most: a bigger batch (a reconnect, a burst) snaps. */
export const MAX_BATCH = 12;

/** Timings, in ms: tune them in Storybook (Views/Agent View, Motion). */
export const T = {
	claim: 320,
	squash: 120,
	hop: 380,
	flash: 120,
	rise: 330,
	plus: 450,
	fall: 380,
	warn: 160,
	ready: 200,
	shift: 180,
	avatar: 240,
	score: 240
};

const reducedMotion = () => typeof matchMedia !== 'undefined' && matchMedia('(prefers-reduced-motion: reduce)').matches;
/** Classic glides; the brutalist themes step. */
const classic = () => document.documentElement.dataset.theme === 'classic';
/** Classic's easing for every move: an ease-out. */
const GLIDE = 'cubic-bezier(0.22, 1, 0.36, 1)';

/** Keyframes that hold each value, then jump: a pose sequence, not a tween (Classic tweens them). */
const poses = (frames: Keyframe[], glide: boolean): Keyframe[] => (glide ? frames : frames.map((f) => ({ ...f, easing: 'step-end' })));
const steps = (n: number) => `steps(${n}, jump-end)`;
/** A move's easing: `n` steps, or Classic's glide. */
const ease = (glide: boolean, n: number) => (glide ? GLIDE : steps(n));
const tr = (x: number, y: number) => `translate(${Math.round(x)}px, ${Math.round(y)}px)`;
/** Points along an arc: few for a stepped hop, enough for a smooth curve when gliding. */
const arcPoints = (glide: boolean) => (glide ? 16 : 6);

/** An arc from (dx, dy) to the origin, `lift` px above the straight line at its middle. */
function arc(dx: number, dy: number, lift: number, n: number): Keyframe[] {
	const out: Keyframe[] = [];
	for (let i = 0; i <= n; i++) {
		const t = i / n;
		out.push({ transform: tr(dx * (1 - t), dy * (1 - t) - lift * 4 * t * (1 - t)), offset: t });
	}
	return out;
}

/** An arc from the origin to (dx, dy), `lift` px above the straight line at its middle. */
function arcTo(dx: number, dy: number, lift: number, n: number): Keyframe[] {
	const out: Keyframe[] = [];
	for (let i = 0; i <= n; i++) {
		const t = i / n;
		out.push({ transform: tr(dx * t, dy * t - lift * 4 * t * (1 - t)), offset: t });
	}
	return out;
}

/** Moves whose block leaves its desk: it flies as a stand-in on the overlay. */
const LEAVES = new Set<Kind>(['complete', 'handoff', 'release', 'lapse']);

interface Move {
	kind: Kind;
	n: number;
	from?: DOMRect;
	/** A stand-in for a block leaving its desk (complete, release, lapse): it flies on the overlay. */
	clone?: HTMLElement;
	/** The desk it left or landed on, for the avatar hop. */
	desk?: string;
	to?: Place;
}

export class Motion {
	/** Mounted blocks by ticket (belt and wells), and desks by identity key. */
	readonly blocks = new Map<number, HTMLElement>();
	readonly desks = new Map<string, HTMLElement>();
	/** The fixed overlay clones fly in. */
	layer: HTMLElement | null = null;

	private live = 0;
	/** This batch glides (Classic): read as it starts to play. */
	private glide = false;
	private anims = new Set<Animation>();
	private primed = false;
	private prev = new Map<number, Place>();
	/** n → when the lease the board last saw on it runs out (ms). */
	private prevExpiry = new Map<number, number>();
	/** What the floor was filtered by, and the belt's length: a change of view, not of the board. */
	private prevView = '';
	/** The whole ready queue last time, drawn or not: a ticket that moves up into the belt's last slots is not new. */
	private prevQueue = new Set<number>();
	/** Each desk's score last time (T-203): a rise pops a "+1". */
	private prevScore = new Map<string, number>();

	/** Svelte action: keep a block's element by ticket. */
	block = (node: HTMLElement, n: number) => this.register(this.blocks, node, n);
	/** Svelte action: keep a desk's element by identity key. */
	desk = (node: HTMLElement, key: string) => this.register(this.desks, node, key);

	private register<K>(map: Map<K, HTMLElement>, node: HTMLElement, k: K) {
		let id = k;
		map.set(id, node);
		return {
			update(next: K) {
				if (map.get(id) === node) map.delete(id);
				id = next;
				map.set(id, node);
			},
			destroy() {
				if (map.get(id) === node) map.delete(id);
			}
		};
	}

	/** Forget everything (the view unmounted): stop and drop what is flying. */
	reset() {
		for (const a of [...this.anims]) a.cancel();
		this.layer?.replaceChildren();
		this.primed = false;
		this.prev = new Map();
		this.prevExpiry = new Map();
		this.prevView = '';
		this.prevQueue = new Set();
		this.prevScore = new Map();
	}

	/**
	 * Diff the floor about to be drawn against the last one. Call before the
	 * DOM updates; run the returned function after it (`tick()`).
	 */
	before(floor: Floor, belt: number[], view: string): (() => void) | undefined {
		const next = new Map<number, Place>();
		belt.forEach((n, i) => next.set(n, { at: 'belt', i }));
		const expiry = new Map<number, number>();
		for (const d of floor.desks) {
			for (const [status, ns] of d.wells)
				for (const n of ns) {
					next.set(n, { at: 'well', desk: d.key, status });
					const l = board.tickets.get(n)?.lease;
					if (l) expiry.set(n, Date.parse(l.expires_at));
				}
		}

		const prev = this.prev;
		const prevExpiry = this.prevExpiry;
		const prevQueue = this.prevQueue;
		const prevScore = this.prevScore;
		this.prev = next;
		this.prevExpiry = expiry;
		this.prevQueue = new Set(floor.belt);
		this.prevScore = new Map(floor.desks.map((d) => [d.key, d.score ?? 0]));
		const viewChanged = view !== this.prevView;
		this.prevView = view;
		if (!this.primed || viewChanged) {
			this.primed = true;
			return;
		}
		if (reducedMotion()) return;

		// ── classify ──
		const now = Date.now();
		const moves: Move[] = [];
		const shifted: number[] = [];
		/** Already queued past the belt's end, now drawn: it steps in with the shift. */
		const entered: number[] = [];
		for (const n of new Set([...prev.keys(), ...next.keys()])) {
			const p = prev.get(n);
			const q = next.get(n);
			if (p?.at === 'belt' && q?.at === 'belt') {
				if (p.i !== q.i) shifted.push(n);
				continue;
			}
			if (p?.at === 'well' && q?.at === 'well' && p.desk === q.desk && p.status === q.status) continue;
			if (q?.at === 'well') {
				moves.push({ kind: p?.at === 'well' ? 'hop' : 'claim', n, desk: q.desk, to: q });
			} else if (p?.at === 'well') {
				const t = board.tickets.get(n);
				const cat = t && board.statusById.get(t.status_id)?.category;
				const kind: Kind =
					cat === 'done'
						? 'complete'
						: t && t.status_id !== p.status
							? 'handoff'
							: (prevExpiry.get(n) ?? Infinity) <= now + 1000
								? 'lapse'
								: 'release';
				moves.push({ kind, n, desk: p.desk, to: q });
			} else if (!p && q?.at === 'belt') {
				if (prevQueue.has(n)) entered.push(n);
				else moves.push({ kind: 'ready', n, to: q });
			}
		}
		/** Desks whose score rose, by how much (a fall just updates; a change of view snapped above). */
		const scored: { desk: string; by: number }[] = [];
		for (const d of floor.desks) {
			const by = (d.score ?? 0) - (prevScore.get(d.key) ?? 0);
			if (by > 0) scored.push({ desk: d.key, by });
		}
		if (!moves.length && !shifted.length && !entered.length && !scored.length) return;
		if (moves.length + scored.length > MAX_BATCH) return;

		// ── read: where the movers are now ──
		for (const m of moves) {
			if (m.kind === 'ready') continue;
			const el = this.blocks.get(m.n);
			if (el) m.from = el.getBoundingClientRect();
		}
		const shiftFrom = new Map<number, DOMRect>();
		for (const n of shifted) {
			const el = this.blocks.get(n);
			if (el) shiftFrom.set(n, el.getBoundingClientRect());
		}

		// ── write: clones of what leaves the page, at the same spot ──
		for (const m of moves) {
			if (!m.from || !LEAVES.has(m.kind)) continue;
			m.clone = this.cloneAt(this.blocks.get(m.n)!, m.from);
		}

		return () => this.after(moves, shiftFrom, entered, scored);
	}

	private after(moves: Move[], shiftFrom: Map<number, DOMRect>, entered: number[], scored: { desk: string; by: number }[]) {
		const g = (this.glide = classic());
		// Blocks still shifting from the last batch: stop them so they measure where they rest.
		for (const n of shiftFrom.keys()) for (const a of this.blocks.get(n)?.getAnimations() ?? []) a.cancel();

		// ── read: where everything landed ──
		const to = new Map<number, { el: HTMLElement; r: DOMRect }>();
		for (const m of moves) {
			if (!m.to) continue;
			const el = this.blocks.get(m.n);
			if (el) to.set(m.n, { el, r: el.getBoundingClientRect() });
		}
		const shiftTo = new Map<number, { el: HTMLElement; r: DOMRect }>();
		for (const n of shiftFrom.keys()) {
			const el = this.blocks.get(n);
			if (el) shiftTo.set(n, { el, r: el.getBoundingClientRect() });
		}
		const deskRect = new Map<string, DOMRect>();
		for (const s of scored) {
			const el = this.desks.get(s.desk);
			if (el) deskRect.set(s.desk, el.getBoundingClientRect());
		}

		// ── write: play each move ──
		const hopped = new Set<string>();
		const avatarHop = (key?: string) => {
			if (!key || hopped.has(key)) return;
			hopped.add(key);
			const av = this.desks.get(key)?.querySelector<HTMLElement>('[data-avatar]');
			if (av) this.run(av, poses([{ transform: 'none' }, { transform: 'translateY(-4px)' }, { transform: 'none' }], g), { duration: T.avatar, easing: g ? GLIDE : 'linear' });
		};
		for (const m of moves) {
			const dest = to.get(m.n);
			if (!this.room()) {
				m.clone?.remove();
				continue;
			}
			if (m.clone && !LEAVES.has(m.kind)) m.clone.remove();
			switch (m.kind) {
				case 'claim':
					if (dest) this.claim(dest.el, m.from, dest.r);
					avatarHop(m.desk);
					break;
				case 'hop':
					if (dest && m.from) {
						this.lift(dest.el);
						const a = this.run(dest.el, arc(m.from.left - dest.r.left, m.from.top - dest.r.top, 24, arcPoints(g)), { duration: T.hop, easing: ease(g, 8) });
						a?.finished.then(() => this.squash(dest.el), () => {});
					}
					break;
				case 'handoff':
					if (m.clone) this.rise(m.clone, 0);
					break;
				case 'complete':
					if (m.clone) this.complete(m.clone);
					avatarHop(m.desk);
					break;
				case 'release':
				case 'lapse': {
					// The belt clips its track, so the block flies as its stand-in and
					// the real one shows when it lands (or it falls off the desk's foot).
					if (!m.clone || !m.from) break;
					const clone = m.clone;
					const warn = m.kind === 'lapse' ? T.warn : 0;
					if (m.kind === 'lapse') this.flash(clone, 'var(--expiring)', T.warn, 4);
					const frames = dest
						? arcTo(dest.r.left - m.from.left, dest.r.top - m.from.top, 24, arcPoints(g))
						: [
								{ transform: 'none', opacity: 1 },
								{ transform: 'translateY(40px)', opacity: 0 }
							];
					if (dest) dest.el.style.visibility = 'hidden';
					const a = this.run(clone, frames, { duration: T.fall, delay: warn, easing: ease(g, dest ? 8 : 6), fill: 'forwards' });
					const end = () => {
						clone.remove();
						if (dest) dest.el.style.visibility = '';
					};
					if (a) a.finished.then(end, end);
					else end();
					break;
				}
				case 'ready':
					if (dest) this.run(dest.el, [{ transform: 'translateY(-16px)', opacity: 0 }, { transform: 'none', opacity: 1 }], { duration: T.ready, easing: ease(g, 4) });
					break;
			}
		}
		// A desk scored (T-203): a "+1" pops above it and its number ticks.
		for (const s of scored) {
			const r = deskRect.get(s.desk);
			if (!r || !this.room()) continue;
			this.plusOne(r, s.by);
			const num = this.desks.get(s.desk)?.querySelector<HTMLElement>('[data-score]');
			if (num && this.room()) this.run(num, poses([{ transform: 'none' }, { transform: 'scale(1.35)' }, { transform: 'none' }], g), { duration: T.score, easing: g ? GLIDE : 'linear' });
			if (this.room()) avatarHop(s.desk);
		}
		// The belt closes (or opens) its gap: the blocks behind step over together,
		// and those moving up from past its end step in by the widest gap closed.
		const group = [...shiftTo].map(([n, { el, r }]) => {
			const f = shiftFrom.get(n)!;
			return { el, x: f.left - r.left, y: f.top - r.top };
		});
		const gap = Math.max(0, ...group.map((g) => g.x));
		if (gap > 0)
			for (const n of entered) {
				const el = this.blocks.get(n);
				if (el) group.push({ el, x: gap, y: 0 });
			}
		if (group.length && this.room()) {
			this.live++;
			let left = group.length;
			const done = () => {
				if (--left === 0) this.live--;
			};
			for (const { el, x, y } of group) {
				const a = el.animate([{ transform: tr(x, y) }, { transform: 'none' }], { duration: T.shift, easing: ease(g, 3) });
				a.onfinish = done;
				a.oncancel = done;
			}
		}
	}

	/** Room for one more animation under the cap. */
	private room() {
		return this.live < MAX_LIVE;
	}

	/** Start an animation that counts against the cap. */
	private run(el: Element, frames: Keyframe[], opts: KeyframeAnimationOptions): Animation | undefined {
		const a = el.animate(frames, opts);
		this.live++;
		this.anims.add(a);
		let settled = false;
		const done = () => {
			if (settled) return;
			settled = true;
			this.live--;
			this.anims.delete(a);
		};
		a.addEventListener('finish', done);
		a.addEventListener('cancel', done);
		return a;
	}

	/** A copy of `el` on the overlay at `r`, for a block about to leave the page. */
	private cloneAt(el: HTMLElement, r: DOMRect): HTMLElement {
		const c = el.cloneNode(true) as HTMLElement;
		c.removeAttribute('id');
		c.inert = true;
		Object.assign(c.style, { position: 'fixed', left: `${r.left}px`, top: `${r.top}px`, width: `${r.width}px`, height: `${r.height}px`, margin: '0' });
		(this.layer ?? document.body).appendChild(c);
		return c;
	}

	/** Raise a block above its neighbours for the flight (blocks are positioned: see FloorBlock). */
	private lift(el: HTMLElement) {
		el.style.zIndex = '30';
		const drop = () => (el.style.zIndex = '');
		setTimeout(drop, T.claim + T.hop + T.fall);
	}

	/** Claim: off the belt (or in from above when the belt didn't show it), into the well, then squash. */
	private claim(el: HTMLElement, from: DOMRect | undefined, r: DOMRect) {
		this.lift(el);
		const frames = from
			? [
					{ transform: tr(from.left - r.left, from.top - r.top), offset: 0 },
					{ transform: tr((from.left - r.left) * 0.85, from.top - r.top - 12), offset: 0.2 },
					{ transform: 'none', offset: 1 }
				]
			: [
					{ transform: 'translateY(-48px)', opacity: 0, offset: 0 },
					{ opacity: 1, offset: 0.25 },
					{ transform: 'none', opacity: 1, offset: 1 }
				];
		const a = this.run(el, frames, { duration: T.claim, easing: ease(this.glide, 8), fill: 'backwards' });
		a?.finished.then(() => this.squash(el), () => {});
	}

	/** Landing: squash, stretch, settle (bottom-anchored). */
	private squash(el: HTMLElement) {
		if (!this.room()) return;
		const g = this.glide;
		this.run(el, poses([{ transform: 'scale(1.3, 0.7)' }, { transform: 'scale(0.9, 1.1)' }, { transform: 'none' }], g), { duration: T.squash, easing: g ? GLIDE : 'linear' });
	}

	/** A coloured square over a block, blinking `blinks` frames (on, off, ...); in Classic a rounded one that fades. */
	private flash(el: HTMLElement | undefined, color: string, duration: number, blinks: number) {
		if (!el) return;
		const f = document.createElement('span');
		Object.assign(f.style, { position: 'absolute', inset: '0', background: color, pointerEvents: 'none', borderRadius: this.glide ? '4px' : '' });
		el.appendChild(f);
		const frames = poses(
			Array.from({ length: blinks + 1 }, (_, i) => ({ opacity: i === blinks ? 0 : i % 2 === 0 ? 1 : 0 })),
			this.glide
		);
		const a = f.animate(frames, { duration, fill: 'forwards' });
		a.onfinish = a.oncancel = () => f.remove();
	}

	/** Complete: a lime flash (green in Classic), then the block rises off the desk and is gone. */
	private complete(clone: HTMLElement) {
		this.flash(clone, this.glide ? 'var(--live)' : 'var(--lime)', T.flash, 2);
		this.rise(clone, T.flash);
	}

	/** The block rises off the desk and is gone (a completion, or a hand-off to the next stage). */
	private rise(clone: HTMLElement, delay: number) {
		const a = this.run(clone, [{ transform: 'none', opacity: 1 }, { transform: 'translateY(-36px)', opacity: 0 }], {
			duration: T.rise,
			delay,
			easing: ease(this.glide, 6),
			fill: 'forwards'
		});
		if (a) a.finished.then(() => clone.remove(), () => clone.remove());
		else clone.remove();
	}

	/** A pixel "+1" (or "+n") popping above a desk's header; in Classic a green pill. */
	private plusOne(desk: DOMRect, by = 1) {
		const p = document.createElement('span');
		p.textContent = `+${by}`;
		p.setAttribute('aria-hidden', 'true');
		Object.assign(p.style, {
			position: 'fixed',
			left: `${desk.right - 44}px`,
			top: `${desk.top - 6}px`,
			...(this.glide
				? { font: '600 12px var(--app-font)', color: '#fff', background: 'var(--live)', borderRadius: '999px', padding: '0 7px', lineHeight: '18px' }
				: { font: '700 13px var(--pixel-font)', color: '#000', background: 'var(--lime)', border: '2px solid #000', padding: '0 3px', lineHeight: '16px' })
		});
		(this.layer ?? document.body).appendChild(p);
		const a = this.run(p, [{ transform: 'none', opacity: 1, offset: 0 }, { opacity: 1, offset: 0.66 }, { transform: 'translateY(-24px)', opacity: 0, offset: 1 }], {
			duration: T.plus,
			easing: ease(this.glide, 6),
			fill: 'forwards'
		});
		if (a) a.finished.then(() => p.remove(), () => p.remove());
		else p.remove();
	}
}

/** The one floor on the page. */
export const motion = new Motion();
