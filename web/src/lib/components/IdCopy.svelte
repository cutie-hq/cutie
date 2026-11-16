<script lang="ts">
	import Copy from '@lucide/svelte/icons/copy';
	import Check from '@lucide/svelte/icons/check';
	import { fmtId } from '$lib/types';

	/*
	 * The copy button for ticket ids: one for the whole app, mounted once.
	 * It appears beside the id under the pointer (TicketId's span, a markdown
	 * ticket link, or the id of the card, row or option being hovered) and
	 * beside the id in a focused control, so cards carry no button, state or
	 * listener of their own, and the button is never nested inside the
	 * button or link that holds the id. Inside a dialog, popover or toast it
	 * moves into that container, so the focus trap and outside-click leave it
	 * be and it stacks above the container.
	 */

	const ID = '[data-tid], a[data-ticket]';
	const HOLDER = 'button, [role="button"], [role="option"]';
	const HOST = '[data-slot="dialog-content"], [data-slot="popover-content"], [data-sonner-toast]';
	/** Space between the id and the button; the button's ::before spans it so the pointer can cross. */
	const GAP = 4;

	let btn: HTMLButtonElement;
	let id = $state('');
	let copied = $state(false);
	let anchor: Element | null = null;
	/** The focused control holding the id, while the button shows for keyboard use. */
	let holder: HTMLElement | null = null;
	/** A holder the button handed focus back to: its next Tab moves on. */
	let passTab: HTMLElement | null = null;
	let timer: ReturnType<typeof setTimeout> | undefined;
	/** The fallback copy's scratch textarea: its focus is ours, not the user's. */
	let scratch: HTMLTextAreaElement | null = null;

	const idOf = (el: HTMLElement) => el.dataset.tid ?? fmtId(Number(el.dataset.ticket));

	function show(el: HTMLElement) {
		if (el === anchor && !btn.hidden) return;
		const t = idOf(el);
		if (!t) return hide();
		anchor = el;
		if (t !== id) {
			id = t;
			copied = false;
		}
		const host = el.closest<HTMLElement>(HOST) ?? document.body;
		if (btn.parentNode !== host) host.appendChild(btn);
		// Measure the containing block's origin, whatever it is (a transformed dialog, the page).
		btn.style.left = btn.style.top = '0px';
		btn.hidden = false;
		const o = btn.getBoundingClientRect();
		const r = el.getBoundingClientRect();
		btn.style.left = `${r.right + GAP - o.left}px`;
		btn.style.top = `${r.top + r.height / 2 - o.height / 2 - o.top}px`;
	}

	function hide() {
		if (btn.hidden) return;
		if (btn.contains(document.activeElement)) return;
		btn.hidden = true;
		anchor = null;
	}

	function over(e: PointerEvent) {
		const t = e.target as Element;
		if (btn.contains(t)) return;
		if (e.buttons) return hide(); // a drag in progress
		const el = t.closest<HTMLElement>(ID) ?? t.closest(HOLDER)?.querySelector<HTMLElement>(ID);
		if (el) show(el);
		else if (!holder) hide();
	}

	function focusin(e: FocusEvent) {
		const t = e.target as HTMLElement;
		if (btn.contains(t) || t === scratch) return;
		if (t !== passTab) passTab = null;
		const was = holder;
		holder = null;
		const el = t.matches?.(':focus-visible') ? (t.matches(ID) ? t : t.querySelector<HTMLElement>(ID)) : null;
		if (el) {
			show(el);
			holder = t;
		} else if (was) hideNow(); // focus left the id it showed for; a hover-shown button stays
	}

	/** Tab from a focused holder steps into the button; the button hands focus back. */
	function tab(e: KeyboardEvent) {
		if (e.key !== 'Tab' || e.shiftKey || !holder || btn.hidden) return;
		if (document.activeElement !== holder || passTab === holder) return;
		e.preventDefault();
		e.stopPropagation(); // a dialog's focus trap would also act on this Tab and wrap focus away
		btn.focus();
	}

	function onkey(e: KeyboardEvent) {
		if (e.key !== 'Tab' && e.key !== 'Escape') return;
		e.preventDefault();
		e.stopPropagation();
		const back = holder;
		passTab = back;
		if (back) back.focus();
		else btn.blur();
	}

	async function write(text: string): Promise<boolean> {
		try {
			await navigator.clipboard.writeText(text);
			return true;
		} catch {
			// No clipboard API outside a secure context: the old way, or nothing.
		}
		const focused = document.activeElement as HTMLElement | null;
		try {
			const ta = (scratch = document.createElement('textarea'));
			ta.value = text;
			ta.setAttribute('readonly', '');
			ta.style.cssText = 'position:fixed;top:0;left:0;opacity:0';
			(btn.parentNode ?? document.body).appendChild(ta);
			ta.select();
			return document.execCommand('copy');
		} catch {
			return false;
		} finally {
			scratch?.remove();
			scratch = null;
			focused?.focus();
		}
	}

	async function onclick(e: MouseEvent) {
		e.stopPropagation();
		e.preventDefault();
		if (!(await write(id))) return;
		copied = true;
		clearTimeout(timer);
		timer = setTimeout(() => (copied = false), 1200);
	}

	const stop = (e: Event) => e.stopPropagation();
	/** A click must not move focus: it would leave a picker's search box, or drop to the body once the button hides. */
	const keepFocus = (e: Event) => e.preventDefault();

	$effect(() => {
		const passive = { passive: true };
		const capture = { capture: true, passive: true };
		document.addEventListener('pointerover', over, passive);
		document.addEventListener('focusin', focusin);
		document.addEventListener('keydown', tab, true);
		document.addEventListener('pointerdown', hideUnlessOn, capture);
		window.addEventListener('scroll', hideNow, capture);
		window.addEventListener('wheel', hideNow, passive);
		window.addEventListener('resize', hideNow);
		// Its own listeners are native: the button lives outside the app's root.
		btn.addEventListener('click', onclick);
		btn.addEventListener('keydown', onkey);
		btn.addEventListener('pointerdown', stop);
		btn.addEventListener('mousedown', keepFocus);
		return () => {
			document.removeEventListener('pointerover', over);
			document.removeEventListener('focusin', focusin);
			document.removeEventListener('keydown', tab, true);
			document.removeEventListener('pointerdown', hideUnlessOn, true);
			window.removeEventListener('scroll', hideNow, true);
			window.removeEventListener('wheel', hideNow);
			window.removeEventListener('resize', hideNow);
			clearTimeout(timer);
			btn.remove();
		};
	});

	function hideUnlessOn(e: Event) {
		if (!btn.contains(e.target as Node)) hideNow();
	}
	function hideNow() {
		if (btn.hidden) return;
		btn.hidden = true;
		anchor = null;
		holder = null;
	}
</script>

<!-- A fixed wrapper: the button moves out of it (into a dialog, say), and Svelte must not lose track of where it rendered. -->
<div class="contents">
	<button
		bind:this={btn}
		type="button"
		hidden
		class="absolute z-[60] inline-flex size-[18px] cursor-pointer items-center justify-center rounded bg-surface text-muted-ink ring-1 ring-hairline hover:text-ink before:absolute before:inset-y-0 before:-left-[4px] before:w-[4px] before:content-['']"
		aria-label="Copy {id}"
		title={copied ? 'Copied' : `Copy ${id}`}
	>
		{#if copied}<Check class="size-3" />{:else}<Copy class="size-3" />{/if}
	</button>
</div>
