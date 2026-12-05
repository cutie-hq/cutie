<!--
	"Move to…" (T-166): the phone's stand-in for drag. Like drag, it changes
	status only, never priority. Opened by a long-press on a card or from the
	ticket sheet.
-->
<script lang="ts">
	import { board } from '$lib/store.svelte';
	import { phoneUi } from '$lib/phone.svelte';
	import { fmtId, statusLabel } from '$lib/types';
	import BottomSheet from './BottomSheet.svelte';
	import Check from '@lucide/svelte/icons/check';

	const n = $derived(phoneUi.move);
	const t = $derived(n === null ? undefined : board.tickets.get(n));

	function pick(id: number) {
		const at = n;
		phoneUi.move = null;
		if (at !== null) board.moveTo(at, id);
	}
</script>

<BottomSheet stacked open={n !== null && !!t && board.canWrite} onclose={() => (phoneUi.move = null)} label="Move {n === null ? 'ticket' : fmtId(n)}" title="Move {n === null ? '' : fmtId(n)} to">
	{#if t}
		{#if t.lease}
			<p class="mt-1 text-[14px] text-muted-ink">Moving it releases {board.nameOf(t.lease.holder)}’s lease. The next stage claims it from there.</p>
		{/if}
		<ul class="mt-3">
			{#each board.ordered as s (s.id)}
				{@const current = s.id === t.status_id}
				<li>
					<button
						class="flex h-[52px] w-full items-center gap-3 border-b border-hairline/70 text-left text-[16px]"
						aria-current={current ? 'true' : undefined}
						onclick={() => (current ? (phoneUi.move = null) : pick(s.id))}
					>
						<span class="size-2.5 rounded-full" style:background="var(--cat-{s.category})"></span>
						<span class="flex-1" class:font-bold={current}>{statusLabel(s)}</span>
						{#if current}<span class="flex items-center gap-1 text-[14px] text-muted-ink"><Check class="size-4" />current</span>
						{:else if s.id === board.readyStatusId}<span class="text-[14px] text-muted-ink">agents claim from here</span>{/if}
					</button>
				</li>
			{/each}
		</ul>
	{/if}
</BottomSheet>
