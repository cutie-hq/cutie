import { board } from '$lib/store.svelte';

/*
 * Pointer-event drag and drop that works inside virtualised columns. The
 * dragged card is cloned into a fixed "ghost" that follows the pointer; drop
 * zones resolve a pointer position into a target status from their own
 * geometry, so no per-card hit testing is needed. Dropping changes status
 * only: order within a status is the claim order (priority, then age).
 */

export interface DropTarget {
	zone: string;
	status_id: number;
	/** Optional highlight band (px within the zone's scroll content), for the list's groups. */
	band?: { y: number; h: number };
}

export interface Zone {
	id: string;
	scroller: () => HTMLElement | null;
	resolve: (clientX: number, clientY: number, n: number) => DropTarget | null;
}

const EDGE = 56;
const zones = new Map<Element, Zone>();

class Dnd {
	n = $state<number | null>(null);
	target = $state.raw<DropTarget | null>(null);
	/** Horizontal scroller (the board), auto-scrolled near its edges. */
	hscroll: HTMLElement | null = null;

	private ghost: HTMLElement | null = null;
	private gx = 0;
	private gy = 0;
	private x = 0;
	private y = 0;
	private loop = 0;

	start(n: number, src: HTMLElement, e: PointerEvent) {
		const r = src.getBoundingClientRect();
		this.gx = e.clientX - r.left;
		this.gy = e.clientY - r.top;
		const g = src.cloneNode(true) as HTMLElement;
		Object.assign(g.style, {
			position: 'fixed',
			left: '0',
			top: '0',
			width: `${r.width}px`,
			height: `${r.height}px`,
			zIndex: '70',
			pointerEvents: 'none',
			boxShadow: '0 14px 32px rgb(15 23 42 / 0.22)',
			rotate: '1.5deg',
			willChange: 'transform'
		});
		document.body.appendChild(g);
		this.ghost = g;
		this.n = n;
		document.body.style.cursor = 'grabbing';
		document.body.style.userSelect = 'none';
		this.move(e.clientX, e.clientY);
		this.loop = requestAnimationFrame(this.autoscroll);
	}

	move(x: number, y: number) {
		this.x = x;
		this.y = y;
		if (this.ghost) this.ghost.style.transform = `translate(${x - this.gx}px, ${y - this.gy}px)`;
		this.hit();
	}

	private hit() {
		if (this.n === null) return;
		const el = document.elementFromPoint(this.x, this.y)?.closest('[data-dropzone]');
		const z = el ? zones.get(el) : undefined;
		const t = z ? z.resolve(this.x, this.y, this.n) : null;
		const cur = this.target;
		if (t?.zone !== cur?.zone || t?.status_id !== cur?.status_id || t?.band?.y !== cur?.band?.y) this.target = t;
	}

	private autoscroll = () => {
		if (this.n === null) return;
		const el = document.elementFromPoint(this.x, this.y)?.closest('[data-dropzone]');
		const sc = el ? zones.get(el)?.scroller() : null;
		let moved = false;
		if (sc) {
			const r = sc.getBoundingClientRect();
			const v = this.y < r.top + EDGE ? -(r.top + EDGE - this.y) : this.y > r.bottom - EDGE ? this.y - (r.bottom - EDGE) : 0;
			if (v) {
				sc.scrollTop += v * 0.35;
				moved = true;
			}
		}
		const h = this.hscroll;
		if (h) {
			const r = h.getBoundingClientRect();
			const v = this.x < r.left + EDGE ? -(r.left + EDGE - this.x) : this.x > r.right - EDGE ? this.x - (r.right - EDGE) : 0;
			if (v) {
				h.scrollLeft += v * 0.35;
				moved = true;
			}
		}
		if (moved) this.hit();
		this.loop = requestAnimationFrame(this.autoscroll);
	};

	end(drop: boolean) {
		cancelAnimationFrame(this.loop);
		const n = this.n;
		const t = this.target;
		const rect = this.ghost?.getBoundingClientRect();
		this.ghost?.remove();
		this.ghost = null;
		this.n = null;
		this.target = null;
		document.body.style.cursor = '';
		document.body.style.userSelect = '';
		if (drop && n !== null && t) board.moveTo(n, t.status_id, rect);
	}
}

export const dnd = new Dnd();

/** Register an element as a drop zone. */
export function dropzone(node: HTMLElement, zone: Zone) {
	node.dataset.dropzone = zone.id;
	zones.set(node, zone);
	return {
		update(z: Zone) {
			zones.set(node, z);
		},
		destroy() {
			zones.delete(node);
		}
	};
}

/** Make an element draggable as ticket `n`. A press that does not travel is a click. */
export function draggable(node: HTMLElement, n: number) {
	let id = n;
	const down = (e: PointerEvent) => {
		if (e.button !== 0 || !board.canWrite || (e.target as HTMLElement).closest('button, a, input, textarea, [data-nodrag]')) return;
		const sx = e.clientX;
		const sy = e.clientY;
		let dragging = false;
		const move = (ev: PointerEvent) => {
			if (!dragging) {
				if (Math.hypot(ev.clientX - sx, ev.clientY - sy) < 5) return;
				dragging = true;
				dnd.start(id, node, ev);
			}
			dnd.move(ev.clientX, ev.clientY);
		};
		const key = (ev: KeyboardEvent) => {
			if (ev.key === 'Escape' && dragging) {
				ev.stopPropagation();
				finish(false);
			}
		};
		const up = () => finish(true);
		const finish = (drop: boolean) => {
			window.removeEventListener('pointermove', move);
			window.removeEventListener('pointerup', up);
			window.removeEventListener('pointercancel', cancel);
			window.removeEventListener('keydown', key, true);
			if (!dragging) return;
			// Swallow the click that follows a drag.
			window.addEventListener('click', swallow, true);
			setTimeout(() => window.removeEventListener('click', swallow, true), 0);
			dnd.end(drop);
		};
		const swallow = (c: Event) => c.stopPropagation();
		const cancel = () => finish(false);
		window.addEventListener('pointermove', move);
		window.addEventListener('pointerup', up);
		window.addEventListener('pointercancel', cancel);
		window.addEventListener('keydown', key, true);
	};
	node.addEventListener('pointerdown', down);
	return {
		update(next: number) {
			id = next;
		},
		destroy() {
			node.removeEventListener('pointerdown', down);
		}
	};
}
