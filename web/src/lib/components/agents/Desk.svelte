<script lang="ts">
	// One agent identity's desk (T-187): its avatar, name, how many leases it
	// holds and its score (T-203), then a well per floor status whose blocks
	// stack from the bottom, so a busy desk visibly fills. The big number is
	// the score: the stages it reported passed (outcome comments) on the
	// tickets in view, all-time with no filter. A desk holding nothing greys out in place,
	// score and all; one whose leases the filters all hide says so, never idle.
	// Classic draws it as a card, with wells as rounded troughs footed like a
	// board column's header.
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
	/** A busy desk's note: what it holds in view, then any expiring or out of view (an idle one says so in the theme's words). */
	const note = $derived(
		[`${desk.held} held`, late ? `${late} expiring` : '', hidden ? `${hidden} out of view` : ''].filter(Boolean).join(' · ')
	);
	/** Undefined until the passed outcomes load (T-203): the desk shows no number rather than a 0. */
	const scoreText = $derived(desk.score === undefined ? undefined : `${desk.score} stage${desk.score === 1 ? '' : 's'} passed`);
</script>

<article class="desk" class:idle use:motion.desk={desk.key} aria-label="{desk.name}: {scoreText ? `${scoreText}, ` : ''}{idle ? 'idle' : `${desk.held} held`}">
	<header>
		<span class="tile" data-avatar>
			{#if avatar !== undefined}<AgentAvatar index={avatar} {idle} size={32} />{:else}<IdleGlyph />{/if}
		</span>
		<span class="who">
			<span class="name pixel" title={desk.agent ? `${desk.agent} (${desk.holder})` : desk.holder}>{desk.name}</span>
			{#if desk.agent}<span class="sub">{board.nameOf(desk.holder)}</span>{/if}
			<span class="note" class:late
				>{#if idle}<span class="b-only">idle · zzz</span><span class="c-only">Idle</span>{:else}{note}{/if}</span
			>
		</span>
		{#if scoreText}<span class="score pixel" data-score title="Score: {scoreText} on the tickets in view (one per passed outcome comment)">{desk.score}</span>{/if}
	</header>
	{#if statuses.length}
		<div class="wells" style:grid-template-columns="repeat({statuses.length}, minmax(0, 1fr))">
			{#each statuses as s (s.id)}
				{@const ns = desk.wells.get(s.id) ?? []}
				<div class="well-col">
					<div class="well">
						{#each ns as n (n)}<FloorBlock {n} leased />{/each}
					</div>
					<span class="foot"
						><span class="bar" aria-hidden="true" style:background="var(--cat-{s.category})"></span><span class="pixel">{statusLabel(s)}</span><span
							class="tnum">{ns.length}</span
						></span
					>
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
	.score {
		display: inline-block;
		font-size: 22px;
		font-weight: 700;
		line-height: 1;
	}
	.idle .name,
	.idle .score {
		color: var(--muted-ink);
	}
	/* Idle (nothing held anywhere) fades far and sits flat, in every theme, so
	   an idle fleet reads at a glance. Leases out of view are not idle. */
	.desk.idle {
		box-shadow: none;
		opacity: 0.4;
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
	.bar,
	.c-only {
		display: none;
	}
	:global(:root[data-theme='classic']) .b-only {
		display: none;
	}
	:global(:root[data-theme='classic']) .c-only {
		display: inline;
	}
	:global(:root[data-theme='classic']) .desk {
		border: 1px solid var(--hairline);
		border-radius: var(--radius);
		padding: 12px;
	}
	:global(:root[data-theme='classic']) .tile {
		--avatar-tile: var(--ground);
		border-radius: 8px;
		background: var(--ground);
	}
	:global(:root[data-theme='classic']) .name {
		font-weight: 600;
	}
	:global(:root[data-theme='classic']) .sub,
	:global(:root[data-theme='classic']) .note {
		font-size: 12px;
	}
	:global(:root[data-theme='classic']) .score {
		font-size: 20px;
		font-weight: 600;
		font-variant-numeric: tabular-nums;
	}
	:global(:root[data-theme='classic']) .well {
		border: 0;
		border-radius: 6px;
	}
	:global(:root[data-theme='classic']) .foot {
		align-items: center;
		justify-content: flex-start;
		gap: 6px;
		font-size: 12px;
	}
	:global(:root[data-theme='classic']) .foot .bar {
		display: block;
		flex: none;
		width: 3px;
		height: 14px;
		border-radius: 9999px;
	}
	:global(:root[data-theme='classic']) .foot .pixel {
		font-size: 12px;
		font-weight: 500;
	}
	:global(:root[data-theme='classic']) .foot .tnum {
		margin-left: auto;
		color: var(--muted-ink);
	}
</style>
