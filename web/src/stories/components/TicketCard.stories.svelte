<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { board } from '$lib/store.svelte';
	import type { Category, Ticket } from '$lib/types';
	import TicketCard from '$lib/components/TicketCard.svelte';
	import { bootBoard } from '../board';

	/*
	 * The card reads the board store, so the stories boot it on the
	 * in-browser simulator (../board.ts) and pick tickets by kind (the story
	 * name's first word). The status shows as the card's category colour. A
	 * leased card shows its holder's avatar and name on the lease bar (T-26),
	 * in each theme.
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
</script>

{#snippet card(_args: unknown, { loaded }: { loaded: Record<string, unknown> })}
	<div data-shot style="width: 300px">
		{#if typeof loaded.n === 'number'}<TicketCard n={loaded.n} />{:else}<p>No seeded ticket of this kind.</p>{/if}
	</div>
{/snippet}

<Story name="Todo" template={card} />
<Story name="Leased" template={card} />
<Story name="Leased (brutalist dark)" globals={{ theme: 'dark', board: '' }} template={card} />
<Story name="Leased (Classic)" globals={{ theme: 'light', board: 'classic' }} template={card} />
<Story name="Blocked" template={card} />
<Story name="Epic" template={card} />
<Story name="Done" template={card} />
<Story name="Cancelled" template={card} />
