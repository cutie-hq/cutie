<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { board } from '$lib/store.svelte';
	import type { Category, Ticket } from '$lib/types';
	import TicketCard from '$lib/components/TicketCard.svelte';
	import { bootBoard, keepAgents, seedAgent } from '../board';

	/*
	 * The card reads the board store, so the stories boot it on the
	 * in-browser simulator (../board.ts) and pick tickets by kind (the story
	 * name's first word). The status shows as the card's category colour. A
	 * leased card's lease bar shows the agent's avatar, the agent's name and
	 * its human's (T-26), in each theme.
	 */

	const category = (t: Ticket): Category | undefined => board.statusById.get(t.status_id)?.category;
	const kinds: Record<string, (t: Ticket) => boolean> = {
		todo: (t) => category(t) === 'todo' && !t.lease && !board.blockedBy(t).length && !board.isContainer(t.n),
		leased: (t) => !!t.lease,
		blocked: (t) => category(t) === 'todo' && board.blockedBy(t).length > 0,
		epic: (t) => !!board.progress(t.n),
		done: (t) => category(t) === 'done',
		cancelled: (t) => category(t) === 'cancelled'
	};

	const { Story } = defineMeta({
		title: 'Components/TicketCard',
		component: TicketCard,
		parameters: { layout: 'padded' },
		loaders: [
			async ({ name }) => {
				await bootBoard();
				const pick = kinds[name.toLowerCase().split(' ')[0]];
				return { n: [...board.tickets.values()].find(pick)?.n };
			}
		]
	});

	/**
	 * A story `beforeEach` for the leased cards: the simulator's agents claim
	 * without token names, so the picked card's lease becomes that of Anna
	 * Kowalski's agent fizz. The card and the board's avatars and people go
	 * back when the story is left (the board is shared).
	 */
	function agentLease({ loaded }: { loaded: Record<string, unknown> }) {
		const t = typeof loaded.n === 'number' ? board.tickets.get(loaded.n) : undefined;
		if (!t?.lease) return;
		const restore = keepAgents();
		seedAgent('anna', undefined, undefined, 'Anna Kowalski');
		seedAgent('anna', 'fizz', 17);
		board.tickets.set(t.n, { ...t, lease: { ...t.lease, holder: 'anna', agent: 'fizz' } });
		return () => {
			board.tickets.set(t.n, t);
			restore();
		};
	}
</script>

{#snippet card(_args: unknown, { loaded }: { loaded: Record<string, unknown> })}
	<div data-shot style="width: 300px">
		{#if typeof loaded.n === 'number'}<TicketCard n={loaded.n} />{:else}<p>No seeded ticket of this kind.</p>{/if}
	</div>
{/snippet}

<Story name="Todo" template={card} />
<Story name="Leased" beforeEach={agentLease} template={card} />
<Story name="Leased (brutalist dark)" globals={{ theme: 'dark', board: '' }} beforeEach={agentLease} template={card} />
<Story name="Leased (Classic)" globals={{ theme: 'light', board: 'classic' }} beforeEach={agentLease} template={card} />
<Story name="Blocked" template={card} />
<Story name="Epic" template={card} />
<Story name="Done" template={card} />
<Story name="Cancelled" template={card} />
