<script lang="ts">
	import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
	import { board } from '$lib/store.svelte';
	import Pause from '@lucide/svelte/icons/pause';
	import Play from '@lucide/svelte/icons/play';
	import Zap from '@lucide/svelte/icons/zap';
	import Unplug from '@lucide/svelte/icons/unplug';

	/** Phone top bar (T-166): the dot and a short label, no cursor. */
	let { compact = false }: { compact?: boolean } = $props();

	const label = $derived(
		board.link === 'live'
			? board.sim.paused
				? 'Agents paused'
				: 'Live'
			: board.link === 'reconnecting'
				? 'Reconnecting...'
				: board.link === 'signed-out'
					? 'Signed out'
					: 'Connecting...'
	);
</script>

<DropdownMenu.Root>
	<DropdownMenu.Trigger
		class="inline-flex h-8 items-center gap-2 rounded-md px-2 text-[12.5px] hover:bg-surface"
		title="Live connection and simulator"
	>
		<span class="relative flex size-2">
			{#if board.link === 'live' && !board.sim.paused}
				{#key board.seq}
					<span class="absolute inset-0 rounded-full bg-signal opacity-60 motion-safe:animate-ping [animation-iteration-count:1]"></span>
				{/key}
			{/if}
			<span
				class="relative size-2 rounded-full"
				class:bg-signal={board.link === 'live' && !board.sim.paused}
				class:bg-expiring={board.link !== 'live'}
				class:bg-muted-ink={board.link === 'live' && board.sim.paused}
			></span>
		</span>
		{#if compact}
			<span class="text-[13px] text-muted-ink">{board.link === 'live' ? (board.sim.paused ? 'paused' : 'live') : label}</span>
		{:else}
			<span class="font-medium">{label}</span>
			<span class="tnum text-muted-ink">seq {board.seq.toLocaleString()}</span>
		{/if}
	</DropdownMenu.Trigger>
	<DropdownMenu.Content align="end" class="w-64">
		{#if !board.mock}
			<DropdownMenu.Label class="text-[12px] leading-relaxed font-normal text-muted-ink">
				{board.link === 'live'
					? `Changes stream in as they commit. Cursor ${board.seq.toLocaleString()}.`
					: 'The connection dropped. Changes made meanwhile will arrive when it reconnects.'}
			</DropdownMenu.Label>
		{:else}
		<DropdownMenu.Label class="text-[12px] font-normal text-muted-ink">
			Mock data. Six simulated agents are working the queue.
		</DropdownMenu.Label>
		<DropdownMenu.Separator />
		<DropdownMenu.Item onclick={() => board.setPaused(!board.sim.paused)}>
			{#if board.sim.paused}<Play class="size-4" /> Resume agents{:else}<Pause class="size-4" /> Pause agents{/if}
		</DropdownMenu.Item>
		<DropdownMenu.Sub>
			<DropdownMenu.SubTrigger>Agent speed: {board.sim.speed}×</DropdownMenu.SubTrigger>
			<DropdownMenu.SubContent>
				<DropdownMenu.RadioGroup value={String(board.sim.speed)} onValueChange={(v) => board.setSpeed(Number(v))}>
					{#each [1, 5, 20] as s (s)}
						<DropdownMenu.RadioItem value={String(s)}>{s}×</DropdownMenu.RadioItem>
					{/each}
				</DropdownMenu.RadioGroup>
			</DropdownMenu.SubContent>
		</DropdownMenu.Sub>
		<DropdownMenu.Item onclick={() => board.mock?.burst(200)}>
			<Zap class="size-4" /> Send 200 updates at once
		</DropdownMenu.Item>
		<DropdownMenu.Item onclick={() => board.mock?.dropConnection(3000)}>
			<Unplug class="size-4" /> Drop the connection for 3s
		</DropdownMenu.Item>
		{/if}
	</DropdownMenu.Content>
</DropdownMenu.Root>
