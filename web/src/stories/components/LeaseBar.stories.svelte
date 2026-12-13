<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { board } from '$lib/store.svelte';
	import type { Lease } from '$lib/types';
	import LeaseBar from '$lib/components/LeaseBar.svelte';
	import { keepAgents, seedAgent } from '../board';

	/*
	 * The lease bar on a leased card and in the ticket detail (T-26): who
	 * holds the lease (the agent identity's avatar, then the agent's name and
	 * its human's display name, "fizz · Anna Kowalski"; with no agent, the
	 * holder's name alone), and the countdown. A lease from before avatars
	 * (T-191) shows no avatar; one in its last fifth turns orange. Each state
	 * in brutalist light, brutalist dark and Classic.
	 */
	const { Story } = defineMeta({
		title: 'Components/LeaseBar',
		component: LeaseBar,
		parameters: { layout: 'padded' },
		// Seed before each story (another story booting the simulator replaces the board's avatars and
		// people), and put the shared board back afterwards, so Anna doesn't turn up in later stories.
		beforeEach: () => {
			const restore = keepAgents();
			seedAgent('anna', undefined, 3, 'Anna Kowalski');
			seedAgent('anna', 'fizz', 17);
			seedAgent('anna', 'honey', 29);
			return restore;
		}
	});

	const MIN = 60_000;
	/** A 30-minute lease renewed `ago` minutes back. */
	function lease(holder: string, agent: string | undefined, ago: number): Lease {
		const at = board.now - ago * MIN;
		const iso = (ms: number) => new Date(ms).toISOString();
		return { holder, ...(agent ? { agent } : {}), status_id: 3, acquired_at: iso(at - 40 * MIN), renewed_at: iso(at), expires_at: iso(at + 30 * MIN) };
	}

	const LEASES: Record<string, Lease> = {
		avatar: lease('anna', undefined, 8),
		agent: lease('anna', 'fizz', 12),
		'pre-avatar': lease('ci-bot', undefined, 4),
		expiring: lease('anna', 'honey', 27)
	};
</script>

{#snippet bar(l: Lease)}
	<div data-shot class="w-[288px] bg-ground p-2">
		<div class="rounded-md border-(length:--edge) border-hairline bg-surface px-3 pt-2 pb-2.5">
			<LeaseBar n={0} lease={l} />
		</div>
	</div>
{/snippet}

<Story name="With avatar (brutalist light)" globals={{ theme: 'light', board: '' }} asChild>{@render bar(LEASES['avatar'])}</Story>
<Story name="With avatar (brutalist dark)" globals={{ theme: 'dark', board: '' }} asChild>{@render bar(LEASES['avatar'])}</Story>
<Story name="With avatar (Classic)" globals={{ theme: 'light', board: 'classic' }} asChild>{@render bar(LEASES['avatar'])}</Story>
<Story name="Agent name (brutalist light)" globals={{ theme: 'light', board: '' }} asChild>{@render bar(LEASES['agent'])}</Story>
<Story name="Agent name (brutalist dark)" globals={{ theme: 'dark', board: '' }} asChild>{@render bar(LEASES['agent'])}</Story>
<Story name="Agent name (Classic)" globals={{ theme: 'light', board: 'classic' }} asChild>{@render bar(LEASES['agent'])}</Story>
<Story name="Pre-avatar lease (brutalist light)" globals={{ theme: 'light', board: '' }} asChild>{@render bar(LEASES['pre-avatar'])}</Story>
<Story name="Pre-avatar lease (brutalist dark)" globals={{ theme: 'dark', board: '' }} asChild>{@render bar(LEASES['pre-avatar'])}</Story>
<Story name="Pre-avatar lease (Classic)" globals={{ theme: 'light', board: 'classic' }} asChild>{@render bar(LEASES['pre-avatar'])}</Story>
<Story name="Expiring (brutalist light)" globals={{ theme: 'light', board: '' }} asChild>{@render bar(LEASES['expiring'])}</Story>
<Story name="Expiring (brutalist dark)" globals={{ theme: 'dark', board: '' }} asChild>{@render bar(LEASES['expiring'])}</Story>
<Story name="Expiring (Classic)" globals={{ theme: 'light', board: 'classic' }} asChild>{@render bar(LEASES['expiring'])}</Story>
