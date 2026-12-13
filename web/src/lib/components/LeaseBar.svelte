<script lang="ts">
	import { board } from '$lib/store.svelte';
	import type { Lease } from '$lib/types';
	import AgentAvatar from './AgentAvatar.svelte';

	let { n, lease }: { n: number; lease: Lease } = $props();

	const exp = $derived(Date.parse(lease.expires_at));
	const at = $derived(board.leaseStart(lease));
	const left = $derived(Math.max(0, exp - board.now));
	const clock = $derived(`${Math.floor(left / 60000)}:${String(Math.floor((left % 60000) / 1000)).padStart(2, '0')}`);
	const late = $derived(left < (exp - at) * 0.2);
	// Who holds it: the agent identity's avatar, then the agent's name and its human's ("fizz · Anna
	// Kowalski"); with no agent the holder is the agent, named once.
	const avatar = $derived(board.avatarOf(lease.holder, lease.agent));
	const human = $derived(board.nameOf(lease.holder));
	const tip = $derived(lease.agent ? `${lease.agent} (${human})` : lease.holder);
</script>

<div class="flex items-center gap-2 text-[12px] leading-none">
	<span class="flex min-w-0 flex-1 items-center gap-1.5" title={tip}>
		<AgentAvatar index={avatar} size={12} />
		<span class="truncate font-medium text-signal" class:!text-expiring={late}>{lease.agent ?? human}</span>
		<!-- The human takes only the room the agent's name leaves (basis 0), so it gives way first. -->
		{#if lease.agent}<span class="-ml-0.5 min-w-0 flex-[1_1_0] truncate text-muted-ink">· {human}</span>{/if}
	</span>
	<span class="tnum ml-auto text-muted-ink" title="Lease expires {new Date(exp).toLocaleTimeString()}">{clock}</span>
</div>
<div class="mt-1.5 h-[3px] overflow-hidden rounded-full bg-muted">
	{#key lease.expires_at}
		<div class="lease-bar relative h-full w-full rounded-full bg-signal" style:--d="{exp - at}ms" style:--o="{at - Date.now()}ms">
			<div class="lease-late absolute inset-0 rounded-full bg-expiring" style:--d="{exp - at}ms" style:--o="{at - Date.now()}ms"></div>
		</div>
	{/key}
</div>
