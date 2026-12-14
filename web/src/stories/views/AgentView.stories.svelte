<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { board } from '$lib/store.svelte';
	import { MAX_BATCH, MAX_LIVE, T } from '$lib/floor/motion';
	import AgentView from '$lib/components/agents/AgentView.svelte';
	import { bootBoard } from '../board';

	/*
	 * The Agent View (T-187) on the in-browser simulator, paused so nothing
	 * moves unasked. The simulator's commander holds several leases across
	 * statuses (claimed at a slow speed, so they don't run out while you
	 * look), and three workers have reported stages passed, so their desks
	 * (idle, faded) show scores (T-203). "Motion" plays each move on demand through the simulator's
	 * commander, so the choreography in $lib/floor/motion can be reviewed and
	 * its timings (T) tuned without running agents. The Classic stories show
	 * the same floor in Classic's look (cards, smooth avatars, soft blocks,
	 * gliding motion); the Board toolbar switches any story too.
	 */
	const { Story } = defineMeta({ title: 'Views/Agent View', parameters: { layout: 'fullscreen' } });

	type Move = 'claim' | 'hop' | 'handoff' | 'complete' | 'release' | 'lapse' | 'ready' | 'score';
	const MOVES: { move: Move; label: string }[] = [
		{ move: 'claim', label: 'Claim' },
		{ move: 'hop', label: 'Hop (hold)' },
		{ move: 'handoff', label: 'Hand-off (no hold)' },
		{ move: 'complete', label: 'Complete' },
		{ move: 'release', label: 'Release' },
		{ move: 'lapse', label: 'Lapse' },
		{ move: 'ready', label: 'New ready ticket' },
		{ move: 'score', label: 'Stage passed (a worker)' }
	];

	let floored: Promise<void> | undefined;
	/** Boot the paused simulator, fill the belt, and give the commander six leases across three statuses. */
	function floor(): Promise<void> {
		floored ??= (async () => {
			await bootBoard();
			const mock = board.mock!;
			board.setSpeed(0.05); // 15-minute leases
			const step = async (m: Move) => {
				mock.demo(m);
				await new Promise((r) => setTimeout(r, 30));
			};
			// The small seed has few ready tickets: fill the belt first.
			for (let i = 0; i < 20; i++) mock.demo('ready');
			for (let i = 0; i < 6; i++) await step('claim');
			for (const m of ['hop', 'hop', 'hop'] as Move[]) await step(m);
			for (let i = 0; i < 5; i++) await step('score');
		})();
		return floored;
	}
</script>

{#snippet floorView()}
	{#await floor() then}
		<div style="height: 100vh"><AgentView /></div>
	{/await}
{/snippet}

{#snippet motionView()}
	{#await floor() then}
		<div style="display: flex; height: 100vh; flex-direction: column">
			<div style="display: flex; flex-wrap: wrap; align-items: center; gap: 8px; padding: 8px 16px; border-bottom: 2px solid var(--hairline); background: var(--surface); color: var(--ink); font-size: 12px">
				{#each MOVES as m (m.move)}
					<button style="border: 2px solid var(--hairline); background: var(--surface); padding: 4px 10px; font: inherit; font-weight: 600" onclick={() => board.mock?.demo(m.move)}>{m.label}</button>
				{/each}
				<span style="color: var(--muted-ink)">
					The commander plays each move; a worker reports the stage passed (its desk scores, with the +1). Timings (ms): claim {T.claim}+{T.squash}, hop {T.hop}, hand-off {T.rise}, complete {T.flash}+{T.rise}, release {T.fall}, lapse {T.warn}+{T.fall}. At most {MAX_LIVE} in flight; a batch over {MAX_BATCH} moves snaps. Reduced motion turns it off.
				</span>
			</div>
			<div style="min-height: 0; flex: 1"><AgentView /></div>
		</div>
	{/await}
{/snippet}

<Story name="Floor" asChild>{@render floorView()}</Story>
<Story name="Motion" asChild>{@render motionView()}</Story>
<Story name="Floor (Classic)" globals={{ board: 'classic' }} asChild>{@render floorView()}</Story>
<Story name="Motion (Classic)" globals={{ board: 'classic' }} asChild>{@render motionView()}</Story>
