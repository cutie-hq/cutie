<script lang="ts" module>
	let lib: Promise<typeof import('$lib/markdown')> | undefined;
	/** The renderer, loaded once on first use. */
	const load = () => (lib ??= import('$lib/markdown'));
</script>

<script lang="ts">
	import { board } from '$lib/store.svelte';

	let { text, class: cls = '' }: { text: string; class?: string } = $props();

	let render = $state.raw<((src: string) => string) | null>(null);
	$effect(() => {
		load().then((m) => (render = m.render));
	});
	const html = $derived(render ? render(text) : null);

	// Ticket refs open in place; a modified click (new tab) follows the href.
	function onclick(e: MouseEvent) {
		const a = (e.target as Element).closest<HTMLAnchorElement>('a[data-ticket]');
		if (!a || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
		e.preventDefault();
		board.openTicket(Number(a.dataset.ticket));
	}
</script>

{#if html !== null}
	<!-- Links inside are focusable; this only routes their clicks. -->
	<!-- svelte-ignore a11y_click_events_have_key_events, a11y_no_static_element_interactions -->
	<div class="md {cls}" {onclick}>{@html html}</div>
{:else}
	<div class="whitespace-pre-wrap {cls}">{text}</div>
{/if}
