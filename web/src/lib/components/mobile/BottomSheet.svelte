<!--
	A phone bottom sheet (T-166) on bits-ui's Dialog: focus trap, aria-modal,
	scroll lock. Drag the handle down to dismiss; a `half` sheet pulls up to
	full height and back. `dismissable={false}` is for what must not be lost
	(a secret shown once): no handle, and Escape, outside taps and swipes are
	ignored, so only the sheet's own buttons close it.
-->
<script lang="ts">
	import { Dialog } from 'bits-ui';
	import type { Snippet } from 'svelte';
	import { cn } from '$lib/utils';

	let {
		open = $bindable(false),
		label,
		title,
		dismissable = true,
		stacked = false,
		snap = 'auto',
		expanded = $bindable(false),
		autofocus = false,
		bare = false,
		class: className = '',
		header,
		footer,
		children,
		onclose
	}: {
		open?: boolean;
		/** The dialog's accessible name (and its title, unless `title` is set or a header snippet names it). */
		label: string;
		/** A visible heading; omit to render none (the content then has its own). */
		title?: string;
		dismissable?: boolean;
		/**
		 * Opens over another sheet (Move to… from the ticket sheet): one layer up. A
		 * sheet's portal sits where the sheet was mounted, not where it was opened, so
		 * a sheet mounted early (in the layout) would otherwise open behind a later one.
		 */
		stacked?: boolean;
		/** `auto` fits its content (up to the screen); `half` opens half height and pulls up to full. */
		snap?: 'auto' | 'half';
		expanded?: boolean;
		/** Focus the first field on open; off by default so the keyboard doesn't jump up. */
		autofocus?: boolean;
		/** The content lays itself out (scroll area and footer of its own): no padding, no scroller. */
		bare?: boolean;
		class?: string;
		header?: Snippet;
		footer?: Snippet;
		children: Snippet;
		onclose?: () => void;
	} = $props();

	let drag = $state(0);
	let start: { y: number; id: number } | null = null;

	function close() {
		open = false;
		onclose?.();
	}

	function down(e: PointerEvent) {
		if (!dismissable && snap !== 'half') return;
		start = { y: e.clientY, id: e.pointerId };
		(e.currentTarget as HTMLElement).setPointerCapture(e.pointerId);
	}
	function move(e: PointerEvent) {
		if (!start || e.pointerId !== start.id) return;
		const dy = e.clientY - start.y;
		// Down follows the finger; up only when there is room to grow.
		drag = dy > 0 ? dy : snap === 'half' && !expanded ? Math.max(dy, -120) : 0;
	}
	function up(e: PointerEvent) {
		if (!start || e.pointerId !== start.id) return;
		const dy = e.clientY - start.y;
		start = null;
		drag = 0;
		if (Math.abs(dy) < 6) {
			// A tap on the handle toggles a half sheet.
			if (snap === 'half') expanded = !expanded;
			return;
		}
		if (dy < -50 && snap === 'half') expanded = true;
		else if (dy > 70) {
			if (expanded) expanded = false;
			else if (dismissable) close();
		}
	}
</script>

<Dialog.Root
	bind:open={() => open, (o) => (o ? (open = true) : close())}
>
	<Dialog.Portal>
		<Dialog.Overlay class="fixed inset-0 {stacked ? 'z-[60]' : 'z-50'} bg-ink/45 data-open:animate-in data-open:fade-in-0 data-closed:animate-out data-closed:fade-out-0" />
		<Dialog.Content
			aria-label={label}
			interactOutsideBehavior={dismissable ? 'close' : 'ignore'}
			escapeKeydownBehavior={dismissable ? 'close' : 'ignore'}
			onOpenAutoFocus={(e) => {
				if (autofocus) return;
				e.preventDefault();
				(e.currentTarget as HTMLElement | null)?.focus?.();
			}}
			class={cn(
				'fixed inset-x-0 bottom-0 flex max-h-[calc(100dvh-24px)] flex-col rounded-t-[20px] bg-surface text-ink shadow-[0_-1px_0_var(--hairline)] outline-none',
				'data-open:animate-in data-open:slide-in-from-bottom-10 data-closed:animate-out data-closed:fade-out-0 data-closed:slide-out-to-bottom-10',
				stacked ? 'z-[60]' : 'z-50',
				snap === 'half' && (expanded ? 'h-[calc(100dvh-24px)]' : 'h-[62dvh]'),
				snap === 'half' && 'transition-[height] duration-200 ease-out motion-reduce:transition-none',
				className
			)}
			style={drag ? `transform: translateY(${Math.max(drag, 0)}px); ${drag < 0 ? `height: calc(62dvh + ${-drag}px)` : ''}` : undefined}
			data-phone-sheet
		>
			{#if dismissable || snap === 'half'}
				<div
					class="flex h-6 shrink-0 cursor-grab touch-none items-center justify-center"
					role="presentation"
					onpointerdown={down}
					onpointermove={move}
					onpointerup={up}
					onpointercancel={up}
				>
					<span class="h-[5px] w-10 rounded-full bg-hairline"></span>
				</div>
			{:else}
				<div class="h-5 shrink-0"></div>
			{/if}
			{#if header}
				<div class="shrink-0 px-5">{@render header()}</div>
			{:else if title}
				<Dialog.Title class="shrink-0 px-5 text-[22px] leading-tight font-bold tracking-[-0.01em]">{title}</Dialog.Title>
			{/if}
			{#if bare}
				<div class="flex min-h-0 flex-1 flex-col">{@render children()}</div>
			{:else}
				<div class="min-h-0 flex-1 overflow-y-auto overscroll-contain px-5 pb-[max(20px,env(safe-area-inset-bottom))]" class:pb-3={!!footer}>
					{@render children()}
				</div>
			{/if}
			{#if footer}
				<div class="shrink-0 border-t border-hairline bg-surface px-4 pt-2.5 pb-[max(16px,env(safe-area-inset-bottom))]">
					{@render footer()}
				</div>
			{/if}
		</Dialog.Content>
	</Dialog.Portal>
</Dialog.Root>
