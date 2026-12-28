<script lang="ts" module>
	const KEY = 'cutie.panelWidth';
	/** Default width, as a fraction of the viewport (clamped to 420px–80vw in CSS). */
	const DEFAULT = 0.45;

	function storedFrac() {
		try {
			const v = Number(localStorage.getItem(KEY));
			return v > 0 && v <= 1 ? v : DEFAULT;
		} catch {
			return DEFAULT;
		}
	}
</script>

<script lang="ts">
	import { fly } from 'svelte/transition';
	import { board } from '$lib/store.svelte';
	import { fmtId } from '$lib/types';
	import TicketDetail from './TicketDetail.svelte';

	let { n }: { n: number } = $props();

	let aside = $state<HTMLElement | null>(null);
	// Read once: a drag writes the CSS variable directly, never reactive
	// state, so resizing re-renders nothing (the board least of all).
	const initial = storedFrac();
	let frac = initial;

	const setFrac = (f: number) => aside?.style.setProperty('--panel-frac', String(f));

	function down(e: PointerEvent) {
		if (e.button !== 0) return;
		e.preventDefault();
		(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
		document.body.style.cursor = 'col-resize';
	}
	function move(e: PointerEvent) {
		if (!(e.currentTarget as HTMLElement).hasPointerCapture(e.pointerId)) return;
		const w = window.innerWidth;
		frac = Math.min(Math.max(w - e.clientX, 420), w * 0.8) / w;
		setFrac(frac);
	}
	function up(e: PointerEvent) {
		const el = e.currentTarget as HTMLElement;
		if (!el.hasPointerCapture(e.pointerId)) return;
		el.releasePointerCapture(e.pointerId);
		document.body.style.cursor = '';
		try {
			localStorage.setItem(KEY, frac.toFixed(4));
		} catch {
			// storage unavailable: the width lasts until reload
		}
	}
	function reset() {
		frac = DEFAULT;
		setFrac(frac);
		try {
			localStorage.removeItem(KEY);
		} catch {
			// ignore
		}
	}
</script>

{#if board.tickets.has(n)}
	<aside
		bind:this={aside}
		transition:fly={{ x: 40, duration: 160 }}
		style="--panel-frac: {initial}"
		class="fixed top-[var(--demo-top,0px)] right-0 bottom-0 z-40 flex w-full flex-col border-l border-hairline bg-surface shadow-[-12px_0_32px_rgb(15_23_42/0.08)] md:w-[clamp(420px,calc(var(--panel-frac)*100vw),80vw)]"
		aria-label="{fmtId(n)} details"
	>
		<!-- Resize handle: drag the left edge; double-click resets. Hidden on narrow screens. -->
		<div
			class="group absolute inset-y-0 -left-1 z-10 hidden w-2 cursor-col-resize touch-none md:block"
			role="separator"
			aria-orientation="vertical"
			aria-label="Resize the ticket panel"
			title="Drag to resize, double-click to reset"
			onpointerdown={down}
			onpointermove={move}
			onpointerup={up}
			onpointercancel={up}
			ondblclick={reset}
		>
			<span class="mx-auto block h-full w-0.5 bg-transparent transition-colors group-hover:bg-signal/60 group-active:bg-signal"></span>
		</div>
		<TicketDetail {n} view="panel" />
	</aside>
{/if}
