<script lang="ts">
	import { board } from '$lib/store.svelte';

	/**
	 * A label on a card or list row. Clicking it toggles the label in the board
	 * filter (the same toggle as the Labels menu) without opening the ticket.
	 */
	let { id, name, class: cls = '' }: { id: number; name: string; class?: string } = $props();

	const on = $derived(board.labelFilter.includes(id));
</script>

<button
	type="button"
	class="rounded-full bg-muted px-1.5 py-px hover:bg-ink/10 hover:text-ink brut:rounded-none {cls}"
	class:ring-1={on}
	class:ring-ink={on}
	class:text-ink={on}
	title={on ? `Stop filtering by ${name}` : `Filter by ${name}`}
	aria-pressed={on}
	onclick={(e) => {
		e.stopPropagation();
		board.toggleLabel(id);
	}}>{name}</button
>
