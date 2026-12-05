<!--
	Trust CI jobs (T-166): a CI provider's job tokens sign in as a member,
	with no secret stored in CI. The audience defaults to this server's URL;
	extra claims narrow it further. There is no edit: change means remove and
	add again.
-->
<script lang="ts">
	import type { CIPolicyInput } from '$lib/types';
	import * as kit from '$lib/components/mobile/kit';
	import X from '@lucide/svelte/icons/x';

	let { busy = false, onsubmit }: { busy?: boolean; onsubmit: (v: CIPolicyInput) => void } = $props();

	const PROVIDERS = {
		gitlab: { label: 'GitLab', issuer: 'https://gitlab.com', example: 'project_path:acme/cutie:ref_type:branch:ref:main' },
		github: { label: 'GitHub', issuer: 'https://token.actions.githubusercontent.com', example: 'repo:acme/cutie:ref:refs/heads/main' },
		other: { label: 'Other', issuer: '', example: '' }
	} as const;
	type Provider = keyof typeof PROVIDERS;

	let provider = $state<Provider>('gitlab');
	let issuer = $state('');
	let subject = $state('');
	let principal = $state('');
	let scope = $state<'read' | 'write'>('write');
	let more = $state(false);
	let audience = $state(typeof location === 'undefined' ? '' : location.origin);
	let claims = $state<{ k: string; v: string }[]>([]);

	const iss = $derived(provider === 'other' ? issuer.trim() : PROVIDERS[provider].issuer);
	const valid = $derived(!!iss && !!subject.trim() && /^[A-Za-z0-9._-]{1,64}$/.test(principal.trim()) && !!audience.trim());

	function submit(e: Event) {
		e.preventDefault();
		if (busy || !valid) return;
		const c = Object.fromEntries(claims.filter((x) => x.k.trim() && x.v.trim()).map((x) => [x.k.trim(), x.v.trim()]));
		onsubmit({
			issuer: iss,
			audience: audience.trim(),
			subject: subject.trim(),
			principal: principal.trim(),
			scope,
			...(Object.keys(c).length ? { claims: c } : {})
		});
	}
</script>

<form class="flex flex-col gap-4" onsubmit={submit}>
	<div>
		<span id="ci-prov" class="mb-1.5 block text-[15px] font-medium">Provider</span>
		<div role="radiogroup" aria-labelledby="ci-prov" class="{kit.seg} grid-cols-3">
			{#each Object.entries(PROVIDERS) as [k, p] (k)}
				<button type="button" role="radio" aria-checked={provider === k} class={kit.segOpt} onclick={() => (provider = k as Provider)}>{p.label}</button>
			{/each}
		</div>
	</div>
	{#if provider === 'other'}
		<label class={kit.field}>
			Issuer
			<input bind:value={issuer} type="url" inputmode="url" autocapitalize="none" placeholder="https://gitlab.example.com" class={kit.input} />
			<span class={kit.hint}>A self-hosted provider must also be allowed by the server’s operator (qt serve --ci-issuer).</span>
		</label>
	{/if}
	<label class={kit.field}>
		Which jobs
		<input
			bind:value={subject}
			autocapitalize="none"
			autocomplete="off"
			spellcheck="false"
			placeholder={PROVIDERS[provider].example || 'the job token’s sub claim'}
			class="{kit.input} font-mono text-[15px]"
		/>
		<span class={kit.hint}>The job token’s subject. * matches anything, but write the group out: acme/*, not *.</span>
	</label>
	<label class={kit.field}>
		Acts as
		<input bind:value={principal} autocapitalize="none" autocomplete="off" placeholder="gitlab-ci" maxlength={64} class={kit.input} />
		<span class={kit.hint}>Joins the workspace as a member.</span>
	</label>
	<div>
		<span id="ci-scope" class="mb-1.5 block text-[15px] font-medium">Scope</span>
		<div role="radiogroup" aria-labelledby="ci-scope" class="{kit.seg} grid-cols-2">
			{#each ['read', 'write'] as const as sc (sc)}
				<button type="button" role="radio" aria-checked={scope === sc} class={kit.segOpt} onclick={() => (scope = sc)}>{sc}</button>
			{/each}
		</div>
	</div>
	{#if !more}
		<button type="button" class="h-11 text-left text-[15px] font-medium text-signal" onclick={() => (more = true)}>Audience: this server. Add a claim to match</button>
	{:else}
		<label class={kit.field}>
			Audience
			<input bind:value={audience} autocapitalize="none" class={kit.input} />
			<span class={kit.hint}>The aud the job’s token must carry; this server’s URL unless your CI sets another.</span>
		</label>
		<div class="flex flex-col gap-2">
			<span class="text-[15px] font-medium">Also needs</span>
			{#each claims as c, i (i)}
				<div class="flex items-center gap-2">
					<input bind:value={c.k} aria-label="Claim" placeholder="environment" autocapitalize="none" class="{kit.input} min-w-0 flex-1 font-mono text-[15px]" />
					<span class="text-muted-ink">=</span>
					<input bind:value={c.v} aria-label="Value" placeholder="production" autocapitalize="none" class="{kit.input} min-w-0 flex-1 font-mono text-[15px]" />
					<button type="button" class="grid size-11 shrink-0 place-items-center text-muted-ink" aria-label="Remove claim" onclick={() => (claims = claims.filter((_, j) => j !== i))}><X class="size-4" /></button>
				</div>
			{/each}
			<button type="button" class="h-10 self-start text-[15px] font-medium text-signal" onclick={() => (claims = [...claims, { k: '', v: '' }])}>Add a claim</button>
		</div>
	{/if}
	<button type="submit" class={kit.primary} disabled={busy || !valid}>Trust these jobs</button>
</form>
