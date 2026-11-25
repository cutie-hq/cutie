<script lang="ts">
	import { board } from '$lib/store.svelte';
	import type { Lease } from '$lib/types';

	let { n, lease }: { n: number; lease: Lease } = $props();

	const exp = $derived(Date.parse(lease.expires_at));
	const at = $derived(board.leaseStart(lease));
	const left = $derived(Math.max(0, exp - board.now));
	const clock = $derived(`${Math.floor(left / 60000)}:${String(Math.floor((left % 60000) / 1000)).padStart(2, '0')}`);
	const late = $derived(left < (exp - at) * 0.2);
</script>

<div class="flex items-center gap-2 text-[12px] leading-none">
	<span class="truncate font-medium text-signal" class:!text-expiring={late} title={lease.holder}>{board.nameOf(lease.holder)}</span>
	<span class="tnum ml-auto text-muted-ink" title="Lease expires {new Date(exp).toLocaleTimeString()}">{clock}</span>
</div>
<div class="mt-1.5 h-[3px] overflow-hidden rounded-full bg-muted">
	{#key lease.expires_at}
		<div class="lease-bar relative h-full w-full rounded-full bg-signal" style:--d="{exp - at}ms" style:--o="{at - Date.now()}ms">
			<div class="lease-late absolute inset-0 rounded-full bg-expiring" style:--d="{exp - at}ms" style:--o="{at - Date.now()}ms"></div>
		</div>
	{/key}
</div>
