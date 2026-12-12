<script lang="ts">
	/*
	 * The Agent View (T-187, draft B3 "Floor of desks"): what each agent
	 * holds right now, and at which stage. One desk per agent identity (busy
	 * first, then idle, each A to Z), a well per status that holds any lease,
	 * the ready queue on a belt across the top, and stepped 8-bit motion for
	 * every move ($lib/floor/motion). Read-only by nature: a block opens its
	 * ticket. It follows the project in view and the filter bar.
	 */
	import { onDestroy, tick, untrack } from 'svelte';
	import { board } from '$lib/store.svelte';
	import { statusLabel } from '$lib/types';
	import type { BlockPattern } from '$lib/labelColors';
	import { buildFloor } from '$lib/floor/model';
	import { motion } from '$lib/floor/motion';
	import LabelBlock from '../LabelBlock.svelte';
	import AgentAvatar from '../AgentAvatar.svelte';
	import Belt from './Belt.svelte';
	import Desk from './Desk.svelte';
	import IdleGlyph from './IdleGlyph.svelte';

	/** More idle agents than this fold into a strip of chips. */
	const IDLE_DESKS = 6;
	/** A belt block and the gap after it. */
	const SLOT = 14 + 3;

	const floor = $derived(buildFloor());
	let beltWidth = $state(0);
	const slots = $derived(Math.max(0, Math.floor((beltWidth + 3) / SLOT)));
	const shown = $derived(floor.belt.slice(0, slots));
	const readyName = $derived(board.statusById.get(board.readyStatusId));
	const strip = $derived(floor.idle.length > IDLE_DESKS);

	const KINDS: { name: string; pattern: BlockPattern }[] = [
		{ name: 'feature', pattern: 'solid' },
		{ name: 'bug', pattern: 'black-centre' },
		{ name: 'docs', pattern: 'white-centre' },
		{ name: 'chore', pattern: 'checker' },
		{ name: 'perf', pattern: 'lit-top' }
	];
	const areas = $derived(board.labels.filter((l) => l.name.startsWith('area:')).map((l) => ({ name: l.name.slice(5), fill: board.labelColor(l.name) })));

	// Diff each new floor against the last before the DOM changes; animate after.
	// A change of view (filters, project, search hits, the ready status, belt
	// width) is not a move: it snaps. Each new set of search hits counts as one.
	let hitsSeen = 0;
	const hits = $derived.by(() => {
		void board.searchHits;
		return ++hitsSeen;
	});
	const view = $derived(
		JSON.stringify([
			board.q,
			hits,
			board.labelFilter,
			board.assigneeFilter,
			board.reporterFilter,
			board.priorityFilter,
			board.epicFilter,
			board.hideEpics,
			board.currentProject,
			board.readyStatusId,
			slots
		])
	);
	$effect.pre(() => {
		const f = floor;
		const belt = shown;
		const v = view;
		untrack(() => {
			const after = motion.before(f, belt, v);
			if (after) tick().then(after);
		});
	});
	onDestroy(() => motion.reset());
</script>

<div class="h-full overflow-auto">
	<div class="view">
		<div class="top">
			<div class="intro">
				<h2 class="pixel title">The floor</h2>
				<p class="text-muted-ink">Who holds what, right now, at which stage. Blocks are tickets: colour is the area, the pattern is the kind.</p>
			</div>
			<div class="legend" aria-label="Legend">
				{#each areas as a (a.name)}<span class="key"><LabelBlock fill={a.fill} size={12} />{a.name}</span>{/each}
				<span class="key"><LabelBlock size={12} />no area</span>
				<span class="rule" aria-hidden="true"></span>
				{#each KINDS as k (k.name)}<span class="key"><LabelBlock pattern={k.pattern} size={12} />{k.name}</span>{/each}
				<span class="rule" aria-hidden="true"></span>
				<span class="key"><span class="ring" aria-hidden="true"></span>lease expiring</span>
			</div>
		</div>

		<Belt label={(readyName ? statusLabel(readyName) : 'Ready').toUpperCase()} total={floor.belt.length} {shown} bind:width={beltWidth} />

		<div class="floor">
			{#each floor.busy as d (d.key)}<Desk desk={d} statuses={floor.statuses} />{/each}
			{#if !strip}
				{#each floor.idle as d (d.key)}<Desk desk={d} statuses={floor.statuses} />{/each}
			{/if}
			{#if !floor.busy.length && !floor.idle.length}
				<p class="empty text-muted-ink">No agents yet. A desk appears when an agent claims a ticket.</p>
			{/if}
		</div>

		{#if strip}
			<section class="strip" aria-label="Idle: {floor.idle.length}">
				<span class="pixel label">Idle · zzz</span>
				{#each floor.idle as d (d.key)}
					{@const avatar = board.avatarOf(d.holder, d.agent)}
					<span class="chip" use:motion.desk={d.key} title={d.agent ? `${d.agent} (${d.holder})` : d.holder}>
						{#if avatar !== undefined}<AgentAvatar index={avatar} idle size={16} />{:else}<IdleGlyph size={16} />{/if}
						{d.name}
					</span>
				{/each}
			</section>
		{/if}
	</div>
	<div class="layer" bind:this={motion.layer} aria-hidden="true"></div>
</div>

<style>
	.view {
		display: flex;
		max-width: 1440px;
		flex-direction: column;
		gap: 16px;
		margin: 0 auto;
		padding: 8px 16px 32px;
	}
	.top {
		display: flex;
		flex-wrap: wrap;
		align-items: flex-end;
		gap: 12px 24px;
	}
	.intro {
		display: flex;
		flex: 1 1 360px;
		flex-direction: column;
		gap: 4px;
		font-size: 13px;
	}
	.pixel {
		font-family: var(--pixel-font);
		letter-spacing: 0.02em;
	}
	.title {
		margin: 0;
		font-size: 32px;
		font-weight: 700;
		line-height: 1;
		text-transform: uppercase;
	}
	.legend {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px 12px;
		border: 2px solid var(--hairline);
		background: var(--surface);
		padding: 6px 10px;
		font-size: 12px;
	}
	.key {
		display: inline-flex;
		align-items: center;
		gap: 5px;
	}
	.rule {
		width: 2px;
		height: 16px;
		background: var(--hairline);
	}
	.ring {
		width: 12px;
		height: 12px;
		border: 2px solid var(--expiring);
	}
	.floor {
		display: grid;
		grid-template-columns: repeat(auto-fill, minmax(310px, 1fr));
		gap: 16px;
		border: 2px solid var(--hairline);
		background-color: var(--surface);
		background-image: repeating-conic-gradient(var(--ground) 0 25%, var(--surface) 0 50%);
		background-size: 24px 24px;
		padding: 16px;
	}
	@media (max-width: 767px) {
		.view {
			padding: 8px 12px 24px;
		}
		.floor {
			grid-template-columns: minmax(0, 1fr);
			padding: 10px;
		}
	}
	.empty {
		grid-column: 1 / -1;
		margin: 0;
		background: var(--surface);
		padding: 12px;
	}
	.strip {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 8px 14px;
		border: 2px solid var(--hairline);
		background: var(--surface);
		padding: 8px 12px;
		font-size: 12px;
		color: var(--muted-ink);
	}
	.strip .label {
		font-size: 12px;
	}
	.chip {
		position: relative;
		display: inline-flex;
		align-items: center;
		gap: 5px;
	}
	.layer {
		position: fixed;
		inset: 0;
		z-index: 30;
		pointer-events: none;
	}
	.layer :global(*) {
		pointer-events: none;
	}
</style>
