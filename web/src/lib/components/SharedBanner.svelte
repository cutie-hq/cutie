<!--
	Shared-filters mode (T-233): the filters on screen came from a shared link
	and live in the URL, not in this browser's saved filters. Keep these saves
	them as the viewer's own; ✕ closes the shared view. Both end the mode on
	the view's bare path, which the layout reads as the viewer's own filters.
-->
<script lang="ts">
	import { goto } from '$app/navigation';
	import { page } from '$app/state';
	import { board } from '$lib/store.svelte';
	import X from '@lucide/svelte/icons/x';

	const bare = () => goto(board.viewPathOf(page.url.pathname), { keepFocus: true, noScroll: true });

	function close() {
		board.leaveShared();
		bare();
	}

	function keep() {
		board.keepShared();
		bare();
	}
</script>

<div
	role="region"
	aria-label="Shared filters"
	class="flex shrink-0 items-center gap-2 border-b border-signal/30 bg-signal/10 px-4 py-1 text-[12.5px]"
>
	<span class="min-w-0 truncate">Shared filters, not saved to your board</span>
	<span class="text-muted-ink" aria-hidden="true">·</span>
	<button type="button" class="shrink-0 font-medium whitespace-nowrap text-signal hover:underline" onclick={keep} title="Save these filters as your own">Keep these</button>
	<button
		type="button"
		class="ml-auto grid size-7 shrink-0 place-items-center rounded text-muted-ink hover:text-ink"
		onclick={close}
		aria-label="Close the shared view"
		title="Close the shared view"
	>
		<X class="size-4" />
	</button>
</div>
