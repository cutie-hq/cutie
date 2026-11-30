<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { board } from '$lib/store.svelte';
	import { MockBackend } from '$lib/backend/mock';
	import type { Category, Ticket } from '$lib/types';
	import TicketCard from '$lib/components/TicketCard.svelte';

	/*
	 * The card reads the board store, so the stories boot it once on the
	 * in-browser simulator and pick tickets by kind. The seed has no leases,
	 * so the simulator runs until an agent claims one, then pauses so the
	 * cards hold still. The status shows as the card's category colour.
	 */
	async function boot() {
		if (board.backend) return;
		await board.init(new MockBackend(300));
		for (let i = 0; i < 50 && ![...board.tickets.values()].some((t) => t.lease); i++) await new Promise((r) => setTimeout(r, 100));
		board.mock?.setPaused(true);
	}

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
				await boot();
				const pick = kinds[name.toLowerCase()];
				return { n: [...board.tickets.values()].find(pick)?.n };
			}
		]
	});
</script>

{#snippet card(_args: unknown, { loaded }: { loaded: Record<string, unknown> })}
	<div style="width: 300px">
		{#if typeof loaded.n === 'number'}<TicketCard n={loaded.n} />{:else}<p>No seeded ticket of this kind.</p>{/if}
	</div>
{/snippet}

<Story name="Todo" template={card} />
<Story name="Leased" template={card} />
<Story name="Blocked" template={card} />
<Story name="Epic" template={card} />
<Story name="Done" template={card} />
<Story name="Cancelled" template={card} />
