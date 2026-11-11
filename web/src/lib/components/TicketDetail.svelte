<script lang="ts">
	import { tick } from 'svelte';
	import * as Select from '$lib/components/ui/select';
	import { Button } from '$lib/components/ui/button';
	import { Textarea } from '$lib/components/ui/textarea';
	import { board } from '$lib/store.svelte';
	import { fmtId, PRIORITIES, statusLabel, type Change, type Comment } from '$lib/types';
	import { ago } from '$lib/utils';
	import LabelPicker from './LabelPicker.svelte';
	import TicketPicker from './TicketPicker.svelte';
	import LeaseBar from './LeaseBar.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import Markdown from './Markdown.svelte';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import EpicProgress from './EpicProgress.svelte';
	import { graph } from '$lib/graph/state.svelte';
	import Crosshair from '@lucide/svelte/icons/crosshair';
	import Layers from '@lucide/svelte/icons/layers';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import X from '@lucide/svelte/icons/x';
	import Maximize from '@lucide/svelte/icons/maximize-2';
	import Minimize from '@lucide/svelte/icons/minimize-2';
	import Plus from '@lucide/svelte/icons/plus';
	import Link2 from '@lucide/svelte/icons/link-2';
	import Trash2 from '@lucide/svelte/icons/trash-2';

	/**
	 * Everything about one ticket: header, fields, description, comments and
	 * history. The side panel stacks it; the full view lays it out in two
	 * columns (body left, metadata right).
	 */
	let { n, view }: { n: number; view: 'panel' | 'full' } = $props();

	const t = $derived(board.tickets.get(n));
	const status = $derived(t ? board.statusById.get(t.status_id) : undefined);
	const labelList = $derived(
		(t?.labels ?? []).flatMap((id) => {
			const name = board.labelById.get(id)?.name;
			return name ? [{ id, name }] : [];
		})
	);
	const labelNames = $derived(labelList.map((l) => l.name));
	const blocked = $derived(t ? board.blockedBy(t) : []);
	const dependents = $derived(board.dependents(n));
	// Epics (T-17): the parent chain, derived progress and get_plan's waves.
	const crumbs = $derived(board.ancestors(n).reverse());
	const pr = $derived(board.progress(n));
	const container = $derived(board.isContainer(n));
	const plan = $derived(pr ? board.plan(n) : null);

	/** What a plan row says about a ticket: who holds it, or why it can't start. */
	function rowState(x: number): { text: string; cls: string } {
		const r = board.tickets.get(x);
		if (!r) return { text: '', cls: '' };
		const st = board.statusById.get(r.status_id);
		if (r.lease) return { text: r.lease.holder, cls: 'font-medium text-signal' };
		const p = board.progress(x);
		if (p && board.isContainer(x)) return { text: `${p.done}/${p.total - p.cancelled} done`, cls: 'tnum text-muted-ink' };
		if (board.isReady(r)) return { text: 'Ready', cls: 'font-medium text-ink' };
		// Done and cancelled rows don't wait, even on a dependency that was reopened.
		if (board.satisfies(r.status_id)) return { text: st ? statusLabel(st) : '', cls: 'text-muted-ink' };
		const b = board.blockedBy(r);
		if (b.length) return { text: `Waits on ${fmtId(b[0])}${b.length > 1 ? ` +${b.length - 1}` : ''}`, cls: 'text-muted-ink' };
		return { text: st ? statusLabel(st) : '', cls: 'text-muted-ink' };
	}

	// Local drafts: re-seed when the ticket changes underneath, unless the
	// field is being edited.
	let title = $state('');
	let body = $state('');
	let assignee = $state('');
	let editing = $state<string | null>(null);
	$effect(() => {
		const cur = t;
		if (!cur) return;
		if (editing !== 'title') title = cur.title;
		if (editing !== 'body') body = cur.body ?? '';
		if (editing !== 'assignee') assignee = cur.assignee ?? '';
	});

	// Bodies are not in the snapshot; fetch on open.
	$effect(() => {
		board.loadBody(n);
	});
	const bodyLoaded = $derived(t?.body !== undefined);

	// The description shows rendered markdown; writers switch to the raw text
	// to edit it, and leaving the field saves and renders again.
	let bodyEl = $state<HTMLTextAreaElement | null>(null);
	async function editBody() {
		if (!board.canWrite || !bodyLoaded) return;
		editing = 'body';
		await tick();
		bodyEl?.focus();
	}

	let tab = $state<'comments' | 'history'>('comments');
	let comments = $state.raw<Comment[]>([]);
	let history = $state.raw<Change[]>([]);
	let draft = $state('');
	let posting = $state(false);

	$effect(() => {
		void board.activity.get(n);
		const id = n;
		board.backend.comments(id).then((c) => id === n && (comments = c));
		board.backend.history(id).then((h) => id === n && (history = h));
	});

	function commit(field: 'title' | 'body' | 'assignee') {
		editing = null;
		if (!t) return;
		if (field === 'title' && title.trim() && title.trim() !== t.title) board.patch(n, { title: title.trim() });
		if (field === 'body' && t.body !== undefined && body !== t.body) board.patch(n, { body });
		if (field === 'assignee' && assignee.trim() !== (t.assignee ?? '')) board.patch(n, { assignee: assignee.trim() });
	}

	async function post() {
		if (!draft.trim() || posting) return;
		posting = true;
		try {
			await board.backend.addComment(n, draft);
			draft = '';
		} catch (e) {
			board.fail(e, n);
		} finally {
			posting = false;
		}
	}

	// Deletes are permanent and both ask first. Ticket delete is admin-only;
	// comment delete is the author's or an admin's.
	let confirmDelete = $state(false);
	let doomedComment = $state<Comment | null>(null);

	async function deleteComment() {
		const c = doomedComment;
		if (!c || !(await board.deleteComment(n, c.id))) return false;
		comments = comments.filter((x) => x.id !== c.id);
		return true;
	}

	const field = 'grid grid-cols-[104px_minmax(0,1fr)] items-start gap-3 py-1.5';
	const key = 'pt-1 text-[12.5px] text-muted-ink';
	const iconBtn = 'rounded p-1.5 text-muted-ink hover:bg-accent hover:text-ink';
</script>

{#if t}
	<header class="flex h-12 shrink-0 items-center gap-2 border-b border-hairline px-4">
		<span class="h-3.5 w-[3px] rounded-full" style:background="var(--cat-{status?.category})"></span>
		<span class="tnum font-medium">{fmtId(n)}</span>
		<span class="text-muted-ink">v{t.version}</span>
		{#if board.pending.has(n)}<span class="text-[12px] text-signal">Saving...</span>{/if}
		<div class="ml-auto flex items-center gap-0.5">
			{#if view === 'panel'}
				<button onclick={() => board.openTicket(n, 'full')} class={iconBtn} title="Open full view (f)" aria-label="Open full view">
					<Maximize class="size-4" />
				</button>
			{:else}
				<button onclick={() => (board.view = 'panel')} class={iconBtn} title="Show in the side panel (f)" aria-label="Show in the side panel">
					<Minimize class="size-4" />
				</button>
			{/if}
			<!-- After the view toggle: opening the full view focuses its first button, which must not be this one. -->
			{#if board.isAdmin}
				<button onclick={() => (confirmDelete = true)} class="{iconBtn} hover:!text-destructive" title="Delete ticket" aria-label="Delete ticket">
					<Trash2 class="size-4" />
				</button>
			{/if}
			<button onclick={() => board.closeTicket()} class={iconBtn} title="Close (Esc)" aria-label="Close">
				<X class="size-4" />
			</button>
		</div>
	</header>

	{#snippet titleBlock()}
		{#if crumbs.length}
			<nav class="mb-1 flex flex-wrap items-center gap-x-1 px-1.5 text-[12.5px] text-muted-ink" aria-label="Epics this ticket is in">
				{#each crumbs as c (c)}
					<button class="inline-flex max-w-56 items-center gap-1 hover:text-ink" onclick={() => board.openTicket(c)}>
						<Layers class="size-3.5 shrink-0" />
						<span class="tnum shrink-0">{fmtId(c)}</span>
						<span class="truncate">{board.tickets.get(c)?.title}</span>
					</button>
					<ChevronRight class="size-3.5 shrink-0" />
				{/each}
			</nav>
		{/if}
		<textarea
			readonly={!board.canWrite}
			bind:value={title}
			rows="1"
			onfocus={() => (editing = 'title')}
			onblur={() => commit('title')}
			onkeydown={(e) => {
				if (e.key === 'Enter') {
					e.preventDefault();
					(e.currentTarget as HTMLElement).blur();
				}
			}}
			class="w-full resize-none rounded-md border border-transparent bg-transparent px-1.5 py-1 [field-sizing:content] text-[19px] leading-snug font-semibold hover:border-hairline focus:border-signal focus:outline-none"
			aria-label="Title"
		></textarea>

		{#if graph.mounted}
			<div class="mt-2 flex flex-wrap gap-1.5 px-1.5">
				<button
					class="inline-flex h-7 items-center gap-1.5 rounded-md border border-hairline px-2 text-[12.5px] text-muted-ink hover:text-ink"
					class:!text-ink={graph.focus === n}
					aria-pressed={graph.focus === n}
					onclick={() => (graph.focus = graph.focus === n ? null : n)}
				>
					<Crosshair class="size-3.5" /> {graph.focus === n ? 'Show the whole graph' : 'Show only its chain'}
				</button>
				{#if graph.expandable.has(n)}
					<button class="inline-flex h-7 items-center gap-1.5 rounded-md border border-hairline px-2 text-[12.5px] text-muted-ink hover:text-ink" onclick={() => graph.toggle(n)}>
						<Layers class="size-3.5" /> {graph.open.has(n) ? 'Collapse to one card' : 'Show its tickets'}
					</button>
				{/if}
			</div>
		{/if}
		{#if blocked.length}
			<div class="mt-2 flex items-center gap-2 rounded-md bg-muted px-3 py-2 text-[12.5px]">
				<Link2 class="size-3.5 text-muted-ink" />
				Blocked by {blocked.length} open {blocked.length === 1 ? 'ticket' : 'tickets'}. Agents can’t claim it until they’re done.
			</div>
		{/if}
	{/snippet}

	{#snippet fieldsBlock()}
		<div class="mt-3">
			<div class={field}>
				<span class={key}>Status</span>
				<Select.Root type="single" disabled={!board.canWrite} value={String(t.status_id)} onValueChange={(v) => board.moveTo(n, Number(v))}>
					<Select.Trigger size="sm" class="w-48">
						<span class="flex items-center gap-2">
							<span class="size-2 rounded-full" style:background="var(--cat-{status?.category})"></span>
							{status ? statusLabel(status) : ''}
						</span>
					</Select.Trigger>
					<Select.Content>
						{#each board.ordered as s (s.id)}
							<Select.Item value={String(s.id)} label={statusLabel(s)}>
								<span class="size-2 rounded-full" style:background="var(--cat-{s.category})"></span>
								{statusLabel(s)}
							</Select.Item>
						{/each}
					</Select.Content>
				</Select.Root>
			</div>

			<div class={field}>
				<span class={key}>Priority</span>
				<div class="inline-flex w-fit rounded-md border border-hairline p-0.5" role="radiogroup" aria-label="Priority">
					{#each PRIORITIES as p (p)}
						<button
							role="radio"
							aria-checked={t.priority === p}
							disabled={!board.canWrite}
							onclick={() => board.patch(n, { priority: p })}
							class="inline-flex h-7 items-center gap-1.5 rounded px-2.5 text-[12.5px] text-muted-ink hover:text-ink"
							class:!bg-ink={t.priority === p}
							class:!text-surface={t.priority === p}
						>
							<PriorityGlyph {p} />P{p}
						</button>
					{/each}
				</div>
			</div>

			{#if t.lease}
				<div class={field}>
					<span class={key}>Lease</span>
					<div class="rounded-md border border-hairline px-3 py-2">
						<LeaseBar {n} lease={t.lease} />
						<div class="mt-2 flex items-center text-[12px] text-muted-ink">
							{ago(t.lease.acquired_at, board.now) === 'now' ? 'Claimed just now' : `Claimed ${ago(t.lease.acquired_at, board.now)} ago`}
							{#if board.canWrite}
								<button class="ml-auto font-medium text-ink hover:underline" onclick={() => board.release(n)}>Release lease</button>
							{/if}
						</div>
					</div>
				</div>
			{/if}

			<div class={field}>
				<label for="assignee" class={key}>Assignee</label>
				<input
					id="assignee"
					list="people"
					readonly={!board.canWrite}
					bind:value={assignee}
					placeholder="Unassigned"
					onfocus={() => (editing = 'assignee')}
					onblur={() => commit('assignee')}
					onkeydown={(e) => e.key === 'Enter' && (e.currentTarget as HTMLElement).blur()}
					class="h-8 w-48 rounded-md border border-transparent bg-transparent px-2 hover:border-hairline focus:border-signal focus:outline-none"
				/>
				<datalist id="people">
					{#each board.assignees as a (a)}<option value={a}></option>{/each}
				</datalist>
			</div>

			<div class={field}>
				<span class={key}>Labels</span>
				<div class="flex flex-wrap items-center gap-1">
					{#each labelList as l (l.id)}
						{@const on = board.labelFilter.includes(l.id)}
						<span class="inline-flex h-6 items-center gap-1 rounded-full bg-muted pr-1 pl-2 text-[12px]" class:ring-1={on} class:ring-ink={on}>
							<button
								class="hover:underline"
								onclick={() => board.toggleLabel(l.id)}
								title={on ? `Stop filtering by ${l.name}` : `Filter by ${l.name}`}
								aria-pressed={on}>{l.name}</button
							>
							{#if board.canWrite}
								<button
									class="rounded-full p-0.5 text-muted-ink hover:bg-accent hover:text-ink"
									onclick={() => board.patch(n, { labels: labelNames.filter((x) => x !== l.name) })}
									aria-label="Remove {l.name}"><X class="size-3" /></button
								>
							{/if}
						</span>
					{/each}
					{#if board.canWrite}
						<LabelPicker value={labelNames} onchange={(names) => board.patch(n, { labels: names })} />
					{:else if !labelNames.length}
						<span class="pt-1 text-muted-ink">None</span>
					{/if}
				</div>
			</div>

			<div class={field}>
				<span class={key}>Parent</span>
				<div class="flex flex-col gap-1">
					{#if t.parent}
						{@const pt = board.tickets.get(t.parent)}
						<div class="group flex items-center gap-2 rounded-md px-1.5 py-1 hover:bg-accent/60">
							<Layers class="size-3.5 shrink-0 text-muted-ink" />
							<button class="tnum shrink-0 text-muted-ink hover:text-ink hover:underline" onclick={() => board.openTicket(t.parent!)}>{fmtId(t.parent)}</button>
							<span class="truncate">{pt?.title}</span>
							{#if board.canWrite}
								<button
									class="ml-auto rounded p-0.5 text-muted-ink opacity-0 group-hover:opacity-100 hover:text-ink"
									onclick={() => board.patch(n, { parent: 0 })}
									aria-label="Remove from {fmtId(t.parent)}"><X class="size-3.5" /></button
								>
							{/if}
						</div>
					{:else if !board.canWrite}
						<span class="pt-1 text-muted-ink">None</span>
					{/if}
					{#if board.canWrite}
						<TicketPicker
							exclude={[...board.descendants(n), ...(t.parent ? [t.parent] : [])]}
							placeholder="Find the epic by ID or title"
							onpick={(p) => board.patch(n, { parent: p })}
						>
							{#snippet trigger()}
								<span class="inline-flex h-7 items-center gap-1 px-1.5 text-[12.5px] text-muted-ink hover:text-ink">
									<Layers class="size-3.5" /> {t.parent ? 'Move to another epic' : 'Add to an epic'}
								</span>
							{/snippet}
						</TicketPicker>
					{/if}
				</div>
			</div>

			<div class={field}>
				<span class={key}>Depends on</span>
				<div class="flex flex-col gap-1">
					{#each t.depends_on ?? [] as d (d)}
						{@const dt = board.tickets.get(d)}
						{@const ds = dt ? board.statusById.get(dt.status_id) : undefined}
						<div class="group flex items-center gap-2 rounded-md px-1.5 py-1 hover:bg-accent/60">
							<span class="size-2 shrink-0 rounded-full" style:background="var(--cat-{ds?.category})" title={ds ? statusLabel(ds) : ''}></span>
							<button class="tnum shrink-0 text-muted-ink hover:text-ink hover:underline" onclick={() => board.openTicket(d)}>{fmtId(d)}</button>
							<span class="truncate" class:text-muted-ink={board.satisfies(dt?.status_id ?? 0)}>{dt?.title}</span>
							{#if board.canWrite}
								<button
									class="ml-auto rounded p-0.5 text-muted-ink opacity-0 group-hover:opacity-100 hover:text-ink"
									onclick={() => board.patch(n, { depends_on: (t.depends_on ?? []).filter((x) => x !== d) })}
									aria-label="Remove dependency on {fmtId(d)}"><X class="size-3.5" /></button
								>
							{/if}
						</div>
					{/each}
					{#if !board.canWrite}
						{#if !t.depends_on?.length}<span class="pt-1 text-muted-ink">None</span>{/if}
					{:else}
					<TicketPicker
						exclude={[n, ...(t.depends_on ?? [])]}
						onpick={(d) => board.patch(n, { depends_on: [...(t.depends_on ?? []), d] })}
					>
						{#snippet trigger()}
							<span class="inline-flex h-7 items-center gap-1 px-1.5 text-[12.5px] text-muted-ink hover:text-ink">
								<Plus class="size-3.5" /> Add dependency
							</span>
						{/snippet}
					</TicketPicker>
					{/if}
				</div>
			</div>

			{#if dependents.length}
				<div class={field}>
					<span class={key}>Unblocks</span>
					<div class="flex flex-wrap gap-1.5 pt-1">
						{#each dependents.slice(0, 12) as d (d)}
							{@const dp = board.tickets.get(d)?.parent}
							{@const other = dp !== undefined && dp !== t.parent && dp !== n}
							<button
								class="tnum inline-flex items-center gap-1 text-[12.5px] text-muted-ink hover:text-ink hover:underline"
								title={other ? `In epic ${fmtId(dp!)} ${board.tickets.get(dp!)?.title ?? ''}` : undefined}
								onclick={() => board.openTicket(d)}>{fmtId(d)}{#if other}<Layers class="size-3" />{/if}</button
							>
						{/each}
						{#if dependents.length > 12}<span class="text-[12.5px] text-muted-ink">and {dependents.length - 12} more</span>{/if}
					</div>
				</div>
			{/if}

			<div class="{field} text-[12.5px] text-muted-ink">
				<span>Created</span>
				<span>{new Date(t.created_at).toLocaleString()}, last changed {ago(t.updated_at, board.now) === 'now' ? 'just now' : `${ago(t.updated_at, board.now)} ago`}</span>
			</div>
		</div>
	{/snippet}

	{#snippet planRow(x: number)}
		{@const r = board.tickets.get(x)}
		{#if r}
			{@const s = rowState(x)}
			<li>
				<button class="relative flex w-full items-center gap-2 py-1.5 pr-2.5 pl-3.5 text-left hover:bg-accent/60" onclick={() => board.openTicket(x)}>
					<span class="absolute inset-y-1.5 left-1 w-[3px] rounded-full" style:background="var(--cat-{board.statusById.get(r.status_id)?.category})"></span>
					{#if board.isEpic(x)}<Layers class="size-3.5 shrink-0" />{:else}<PriorityGlyph p={r.priority} />{/if}
					<span class="tnum shrink-0 text-[12px] text-muted-ink">{fmtId(x)}</span>
					<span class="min-w-0 flex-1 truncate">{r.title}</span>
					{#if r.parent && r.parent !== n}
						<span class="tnum inline-flex shrink-0 items-center gap-0.5 text-[11.5px] text-muted-ink" title="In {board.tickets.get(r.parent)?.title ?? ''}">
							<Layers class="size-3" />{fmtId(r.parent)}
						</span>
					{/if}
					<span class="shrink-0 text-[12px] {s.cls}">{s.text}</span>
				</button>
			</li>
		{/if}
	{/snippet}

	{#snippet planBlock()}
		{#if pr && plan}
			<section class="mt-5" aria-label="Plan">
				<div class="mb-1.5 flex flex-wrap items-baseline gap-x-3 text-[12.5px]">
					<h3 class="text-[13px] font-semibold">Plan</h3>
					<span class="tnum">{pr.done} of {pr.total - pr.cancelled} done</span>
					{#if pr.active}<span class="tnum text-muted-ink">{pr.active} in progress</span>{/if}
					{#if pr.todo}<span class="tnum text-muted-ink">{pr.todo} to do</span>{/if}
				</div>
				<EpicProgress {pr} h={6} />
				{#if container}
					<p class="mt-2 text-[12.5px] text-muted-ink">Agents can’t claim an epic while it has open children. It becomes claimable once they’re done.</p>
				{/if}
				{#each plan.waves as w, i (i)}
					<h4 class="mt-3 mb-1 text-[12px] font-medium text-muted-ink">Wave {i + 1}</h4>
					<ul class="divide-y divide-hairline rounded-md border border-hairline">
						{#each w as x (x)}{@render planRow(x)}{/each}
					</ul>
				{/each}
				{#if plan.done.length}
					<details class="mt-3">
						<summary class="mb-1 text-[12px] font-medium text-muted-ink hover:text-ink">Done <span class="tnum">({plan.done.length})</span></summary>
						<ul class="divide-y divide-hairline rounded-md border border-hairline">
							{#each plan.done as x (x)}{@render planRow(x)}{/each}
						</ul>
					</details>
				{/if}
			</section>
		{/if}
	{/snippet}

	{#snippet descriptionBlock()}
		<div class="mt-5 mb-1.5 flex items-center">
			<h3 class="text-[13px] font-semibold">Description</h3>
			{#if board.canWrite && bodyLoaded && editing !== 'body' && t.body}
				<button class="ml-auto text-[12.5px] text-muted-ink hover:text-ink" onclick={editBody}>Edit</button>
			{/if}
		</div>
		{#if editing === 'body'}
			<textarea
				bind:this={bodyEl}
				bind:value={body}
				onblur={() => commit('body')}
				placeholder="Add the spec an agent needs to do this work. Markdown works."
				rows="10"
				class="w-full resize-y rounded-md border border-hairline bg-transparent px-3 py-2 font-mono text-[12.5px] leading-relaxed focus:border-signal focus:outline-none"
			></textarea>
		{:else if !bodyLoaded}
			<p class="text-[13.5px] text-muted-ink">Loading...</p>
		{:else if t.body}
			<Markdown text={t.body} class="text-[13.5px] leading-relaxed" />
		{:else if board.canWrite}
			<button
				class="w-full rounded-md border border-dashed border-hairline px-3 py-3 text-left text-[13.5px] text-muted-ink hover:border-muted-ink/40 hover:text-ink"
				onclick={editBody}>Add the spec an agent needs to do this work.</button
			>
		{:else}
			<p class="text-[13.5px] text-muted-ink">No description.</p>
		{/if}
	{/snippet}

	{#snippet activityBlock()}
		<div class="mt-5 flex items-center gap-4 border-b border-hairline text-[13px]">
			{#each [['comments', `Comments ${comments.length || ''}`], ['history', 'History']] as [k, label] (k)}
				<button
					onclick={() => (tab = k as typeof tab)}
					class="-mb-px border-b-2 border-transparent pb-2 text-muted-ink hover:text-ink"
					class:!border-ink={tab === k}
					class:!text-ink={tab === k}
					class:font-medium={tab === k}>{label}</button
				>
			{/each}
		</div>

		{#if tab === 'comments'}
			<ol class="mt-3 flex flex-col gap-3">
				{#each comments as c (c.id)}
					<li>
						<div class="flex items-baseline gap-2 text-[12.5px]">
							<span class="font-medium" class:text-signal={board.isAgent(c.author)}>{c.author}</span>
							<span class="text-muted-ink">{ago(c.created_at, board.now)}</span>
							{#if board.canDeleteComment(c.author)}
								<button class="ml-auto text-muted-ink hover:text-destructive" onclick={() => (doomedComment = c)}>Delete</button>
							{/if}
						</div>
						<Markdown text={c.body} class="mt-0.5 text-[13.5px] leading-relaxed" />
					</li>
				{:else}
					<li class="text-[12.5px] text-muted-ink">No comments yet.</li>
				{/each}
			</ol>
			{#if board.canWrite}
			<div class="mt-4">
				<Textarea
					bind:value={draft}
					rows={3}
					placeholder="Leave a note for the next agent or person"
					onkeydown={(e) => {
						if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) post();
					}}
				/>
				<div class="mt-2 flex items-center justify-end gap-3 text-[12px] text-muted-ink">
					<span>⌘↵ to post</span>
					<Button size="sm" disabled={!draft.trim() || posting} onclick={post}>Comment</Button>
				</div>
			</div>
			{/if}
		{:else}
			<ol class="mt-3 flex flex-col">
				{#each history as h (h.seq)}
					<li class="flex gap-3 border-l border-hairline py-1.5 pl-3 text-[12.5px]">
						<span class="tnum w-10 shrink-0 text-muted-ink">{ago(h.ts, board.now)}</span>
						<span><span class="font-medium" class:text-signal={board.isAgent(h.actor)}>{h.actor}</span> {h.summary ?? h.type}</span>
					</li>
				{:else}
					<li class="text-[12.5px] text-muted-ink">No changes since the board loaded.</li>
				{/each}
			</ol>
		{/if}
	{/snippet}

	{#if view === 'panel'}
		<div class="min-h-0 flex-1 overflow-y-auto px-5 pt-4 pb-8">
			{@render titleBlock()}
			{@render fieldsBlock()}
			{@render planBlock()}
			{@render descriptionBlock()}
			{@render activityBlock()}
		</div>
	{:else}
		<div class="min-h-0 flex-1 overflow-y-auto">
			<div class="grid gap-x-8 px-6 pt-5 pb-10 md:grid-cols-[minmax(0,1fr)_minmax(300px,380px)]">
				<div class="min-w-0">
					{@render titleBlock()}
					{@render planBlock()}
					{@render descriptionBlock()}
					{@render activityBlock()}
				</div>
				<div class="min-w-0 max-md:order-first md:border-l md:border-hairline md:pl-6">
					{@render fieldsBlock()}
				</div>
			</div>
		</div>
	{/if}
	<ConfirmDialog
		bind:open={confirmDelete}
		title="Delete {fmtId(n)}?"
		description="This permanently removes the ticket and cannot be undone. To keep its history, cancel it instead."
		confirmLabel="Delete ticket"
		onconfirm={() => board.deleteTicket(n)}
	/>
	<ConfirmDialog
		bind:open={() => doomedComment !== null, (o) => !o && (doomedComment = null)}
		title="Delete this comment?"
		description="This permanently removes the comment from {fmtId(n)} and cannot be undone."
		confirmLabel="Delete comment"
		onconfirm={deleteComment}
	/>
{/if}
