<script lang="ts">
	import { Button } from '$lib/components/ui/button';
	import { board } from '$lib/store.svelte';
	import { ago } from '$lib/utils';
	import type { SessionInfo } from '$lib/types';

	/* Browser sessions (admin): who is signed in where, and a way to end one. */
	/** rev: bumped when a token is revoked or a person removed, which can end sessions. */
	let { rev = 0 }: { rev?: number } = $props();
	let rows = $state<SessionInfo[] | null>(null);

	async function load() {
		try {
			rows = await board.backend.sessions();
		} catch (e) {
			board.fail(e);
		}
	}
	$effect(() => {
		void rev;
		load();
	});

	async function revoke(s: SessionInfo) {
		try {
			await board.backend.revokeSession(s.id);
			await load();
		} catch (e) {
			board.fail(e);
		}
	}
</script>

<section id="sessions" class="mt-4 scroll-mt-4 rounded-lg border border-hairline bg-surface">
	<header class="border-b border-hairline px-5 py-4">
		<h2 class="text-[15px] font-semibold">Sessions</h2>
		<p class="mt-1 max-w-[62ch] text-muted-ink">Browsers signed in to this workspace. Ending one signs that browser out at once.</p>
	</header>
	{#if rows === null}
		<p class="px-5 py-3 text-muted-ink">Loading...</p>
	{:else}
		<div class="overflow-x-auto">
			<table class="w-full min-w-[520px] text-left">
				<thead class="text-[12px] text-muted-ink">
					<tr class="border-b border-hairline">
						<th class="px-5 py-2 font-medium">Principal</th>
						<th class="px-2 py-2 font-medium">Signed in with</th>
						<th class="px-2 py-2 text-right font-medium">Started</th>
						<th class="px-2 py-2 text-right font-medium">Last seen</th>
						<th class="w-28 px-5"></th>
					</tr>
				</thead>
				<tbody>
					{#each rows as s (s.id)}
						<tr class="border-b border-hairline/70 last:border-0">
							<td class="px-5 py-1.5">{s.principal}<span class="ml-2 text-muted-ink">{s.scope}</span></td>
							<td class="px-2 py-1.5">{s.method === 'oidc' ? 'Identity provider' : 'Token'}</td>
							<td class="tnum px-2 py-1.5 text-right text-muted-ink" title={s.created_at}>{ago(s.created_at)}</td>
							<td class="tnum px-2 py-1.5 text-right text-muted-ink" title={s.last_seen_at}>{ago(s.last_seen_at)}</td>
							<td class="px-5 py-1.5 text-right whitespace-nowrap">
								{#if s.current}
									<span class="text-[12.5px] text-muted-ink">This browser</span>
								{:else}
									<Button size="sm" variant="ghost" aria-label="End session of {s.principal} ({s.id})" onclick={() => revoke(s)}>End</Button>
								{/if}
							</td>
						</tr>
					{/each}
				</tbody>
			</table>
		</div>
	{/if}
</section>
