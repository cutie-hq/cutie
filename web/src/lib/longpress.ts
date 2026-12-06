/*
 * Long-press on touch (T-166): the phone's stand-in for drag. Holding a
 * finger still for `ms` runs `fn`; moving more than a few pixels (a scroll
 * or a swipe) or lifting earlier cancels it, and the click that follows a
 * long-press is swallowed so the card doesn't also open.
 */
export function longpress(node: HTMLElement, fn: (() => void) | null) {
	let cb = fn;
	let timer: ReturnType<typeof setTimeout> | undefined;
	let sx = 0;
	let sy = 0;
	let fired = false;

	const clear = () => {
		clearTimeout(timer);
		timer = undefined;
	};
	const down = (e: PointerEvent) => {
		if (!cb || e.button !== 0) return;
		fired = false;
		sx = e.clientX;
		sy = e.clientY;
		clear();
		timer = setTimeout(() => {
			timer = undefined;
			fired = true;
			navigator.vibrate?.(10);
			cb?.();
		}, 500);
	};
	const move = (e: PointerEvent) => {
		if (timer && Math.hypot(e.clientX - sx, e.clientY - sy) > 8) clear();
	};
	const click = (e: Event) => {
		if (!fired) return;
		fired = false;
		e.stopPropagation();
		e.preventDefault();
	};
	// A long touch also opens the browser's context menu on Android.
	const menu = (e: Event) => {
		if (cb) e.preventDefault();
	};

	node.addEventListener('pointerdown', down);
	node.addEventListener('pointermove', move);
	node.addEventListener('pointerup', clear);
	node.addEventListener('pointercancel', clear);
	node.addEventListener('pointerleave', clear);
	node.addEventListener('click', click, true);
	node.addEventListener('contextmenu', menu);
	return {
		update(next: (() => void) | null) {
			cb = next;
		},
		destroy() {
			clear();
			node.removeEventListener('pointerdown', down);
			node.removeEventListener('pointermove', move);
			node.removeEventListener('pointerup', clear);
			node.removeEventListener('pointercancel', clear);
			node.removeEventListener('pointerleave', clear);
			node.removeEventListener('click', click, true);
			node.removeEventListener('contextmenu', menu);
		}
	};
}
