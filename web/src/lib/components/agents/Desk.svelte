<script lang="ts">
	// One agent identity's desk (T-187): its avatar, name and how many leases
	// it holds, then a well per floor status whose blocks stack from the
	// bottom, so a busy desk visibly fills. A desk holding nothing greys out in
	// place; one whose leases the filters all hide says so, never idle.
	import { board } from '$lib/store.svelte';
	import { statusLabel, type Status } from '$lib/types';
	import { expiring, type Desk } from '$lib/floor/model';
	import { motion } from '$lib/floor/motion';
	import AgentAvatar from '../AgentAvatar.svelte';
	import FloorBlock from './FloorBlock.svelte';
	import IdleGlyph from './IdleGlyph.svelte';

	let { desk, statuses }: { desk: Desk; statuses: Status[] } = $props();

	const idle = $derived(desk.holds === 0);
	const hidden = $derived(desk.holds - desk.held);
	const avatar = $derived(board.avatarOf(desk.holder, desk.agent));
	const late = $derived.by(() => {
		const now = board.now;
		let k = 0;
		for (const ns of desk.wells.values())
			for (const n of ns) {
				const l = board.tickets.get(n)?.lease;
				if (l && expiring(l, now)) k++;
			}
		return k;
	});
	const note = $derived(
		idle
			? 'idle · zzz'
			: late
				? `${late} lease${late === 1 ? '' : 's'} expiring`
				: desk.held === 0
					? `${hidden} lease${hidden === 1 ? '' : 's'} out of view`
					: 'all leases healthy'
	);
</script>

<article class="desk" class:idle use:motion.desk={desk.key} aria-label="{desk.name}: {idle ? 'idle' : `${desk.held} lease${desk.held === 1 ? '' : 's'}`}">
	<header>
		<span class="tile" data-avatar>
			{#if avatar !== undefined}<AgentAvatar index={avatar} {idle} size={32} />{:else}<IdleGlyph />{/if}
		</span>
		<span class="who">
			<span class="name pixel" title={desk.agent ? `${desk.agent} (${desk.holder})` : desk.holder}>{desk.name}</span>
			{#if desk.agent}<span class="sub">{board.nameOf(desk.holder)}</span>{/if}
			<span class="note" class:late>{note}</span>
		</span>
		<span class="held pixel">{desk.held}</span>
	</header>
	{#if statuses.length}
		<div class="wells" style:grid-template-columns="repeat({statuses.length}, minmax(0, 1fr))">
			{#each statuses as s (s.id)}
				{@const ns = desk.wells.get(s.id) ?? []}
				<div class="well-col">
					<div class="well">
						{#each ns as n (n)}<FloorBlock {n} leased />{/each}
					</div>
					<span class="foot"><span class="pixel">{statusLabel(s)}</span><span class="tnum">{ns.length}</span></span>
				</div>
			{/each}
		</div>
	{/if}
</article>

<style>
	.desk {
		position: relative;
		display: flex;
		min-width: 0;
		flex-direction: column;
		gap: 10px;
		border: 2px solid var(--hairline);
		background: var(--surface);
		box-shadow: var(--lift);
		padding: 10px;
	}
	header {
		display: flex;
		align-items: center;
		gap: 10px;
	}
	.tile {
		display: grid;
		flex: none;
		place-items: center;
		width: 36px;
		height: 36px;
		background: var(--surface);
	}
	.who {
		display: flex;
		min-width: 0;
		flex: 1;
		flex-direction: column;
		gap: 2px;
	}
	.name {
		overflow: hidden;
		font-size: 14px;
		font-weight: 700;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.sub,
	.note {
		font-size: 11px;
		color: var(--muted-ink);
	}
	.note.late {
		color: var(--expiring);
		font-weight: 600;
	}
	.held {
		font-size: 22px;
		font-weight: 700;
		line-height: 1;
	}
	.idle .name,
	.idle .held {
		color: var(--muted-ink);
	}
	.wells {
		display: grid;
		gap: 8px;
	}
	.well-col {
		display: flex;
		min-width: 0;
		flex-direction: column;
		gap: 4px;
	}
	.well {
		display: flex;
		min-height: 104px;
		flex-wrap: wrap-reverse;
		align-content: flex-start;
		gap: 2px;
		border: 2px solid var(--hairline);
		border-top-style: dashed;
		background: var(--ground);
		padding: 3px;
	}
	.foot {
		display: flex;
		justify-content: space-between;
		gap: 4px;
		font-size: 11px;
	}
	.foot .pixel {
		overflow: hidden;
		font-size: 10px;
		text-overflow: ellipsis;
		white-space: nowrap;
	}
	.pixel {
		font-family: var(--pixel-font);
		letter-spacing: 0.02em;
	}
</style>
