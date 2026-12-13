<script lang="ts">
	import { tick, untrack } from 'svelte';
	import * as Select from '$lib/components/ui/select';
	import { Button } from '$lib/components/ui/button';
	import { Textarea } from '$lib/components/ui/textarea';
	import { Badge } from '$lib/components/ui/badge';
	import { board } from '$lib/store.svelte';
	import { drafts, editForm, commentForm, type Draft, type DraftField } from '$lib/drafts.svelte';
	import { unkept, when } from '$lib/stash';
	import { bodyTooBig, BODY_LIMIT_HINT } from '$lib/limits';
	import { fmtId, parseId, PRIORITIES, statusLabel, type Attachment, type Change, type Comment, type Link } from '$lib/types';
	import TicketId from '$lib/components/TicketId.svelte';
	import { ago } from '$lib/utils';
	import AssigneePicker from './AssigneePicker.svelte';
	import LabelPicker from './LabelPicker.svelte';
	import TicketPicker from './TicketPicker.svelte';
	import LeaseBar from './LeaseBar.svelte';
	import PriorityGlyph from './PriorityGlyph.svelte';
	import Markdown from './Markdown.svelte';
	import ConfirmDialog from './ConfirmDialog.svelte';
	import DraftReview from './DraftReview.svelte';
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
	import PencilLine from '@lucide/svelte/icons/pencil-line';
	import Paperclip from '@lucide/svelte/icons/paperclip';
	import Ellipsis from '@lucide/svelte/icons/ellipsis';
	import ChevronDown from '@lucide/svelte/icons/chevron-down';
	import * as Popover from '$lib/components/ui/popover';
	import * as DropdownMenu from '$lib/components/ui/dropdown-menu';
	import { phoneUi } from '$lib/phone.svelte';
	import { toast } from 'svelte-sonner';

	/**
	 * Everything about one ticket: header, fields, description, comments and
	 * history. The side panel stacks it; the full view lays it out in two
	 * columns (body left, metadata right).
	 */
	let { n, view, phone }: { n: number; view: 'panel' | 'full'; /** The phone layout (T-166): in the ticket sheet, or as the /tickets/<id> page. */ phone?: 'sheet' | 'page' } = $props();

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
	function rowState(x: number): { text: string; cls: string; title?: string; waits?: number; more?: number } {
		const r = board.tickets.get(x);
		if (!r) return { text: '', cls: '' };
		const st = board.statusById.get(r.status_id);
		if (r.lease) return { text: board.nameOf(r.lease.holder), cls: 'font-medium text-signal', title: r.lease.holder };
		const p = board.progress(x);
		if (p && board.isContainer(x)) return { text: `${p.done}/${p.total - p.cancelled} done`, cls: 'tnum text-muted-ink' };
		if (board.isReady(r)) return { text: 'Ready', cls: 'font-medium text-ink' };
		// Done and cancelled rows don't wait, even on a dependency that was reopened.
		if (board.satisfies(r.status_id)) return { text: st ? statusLabel(st) : '', cls: 'text-muted-ink' };
		const b = board.blockedBy(r);
		if (b.length) return { text: 'Waits on', waits: b[0], more: b.length - 1, cls: 'text-muted-ink' };
		return { text: st ? statusLabel(st) : '', cls: 'text-muted-ink' };
	}

	// Bodies are not in the snapshot; fetch on open.
	$effect(() => {
		board.loadBody(n);
	});
	const bodyLoaded = $derived(t?.body !== undefined);

	/**
	 * Title and description edit with explicit Save / Cancel. The draft lives
	 * in `drafts` (per ticket, stored in this browser), so it survives blur,
	 * switching tickets, the panel ↔ full toggle and a reload. Edit mode is "an
	 * open draft": the title's opens at its first keystroke, the description's
	 * at Edit. (Opened on focus, the title's Save/Cancel bar would collapse on
	 * blur and move whatever the blurring click was aimed at.)
	 *
	 * A draft restored from storage is compared with the field, never the
	 * ticket version (agents bump that constantly): unchanged, it reopens in
	 * edit mode; changed, it is parked behind a banner. Save sends only while
	 * the field still holds the draft's base; otherwise the user must choose
	 * Replace.
	 */
	function editor(field: DraftField) {
		const saved = (id = n) => {
			const x = board.tickets.get(id);
			return (field === 'title' ? x?.title : x?.body) ?? '';
		};
		const loaded = () => field === 'title' || bodyLoaded;
		const text = (v: string) => (field === 'title' ? v.trim() : v);
		const closeIfClean = (id: number) => {
			const d = drafts.get(id, field);
			if (d && !d.parked && !d.restored && text(d.value) === saved(id)) drafts.close(id, field);
		};
		return {
			field,
			get draft() {
				return drafts.get(n, field);
			},
			/**
			 * Open in edit mode: a draft that isn't waiting on its comparison or
			 * parked behind the banner. Read-only shows neither (a principal can
			 * hold a read token too); the draft stays stored for a write session.
			 */
			get editing() {
				const d = this.draft;
				return board.canWrite && !!d && !d.restored && !d.parked;
			},
			get parked() {
				return board.canWrite && !!this.draft?.parked;
			},
			get saved() {
				return saved();
			},
			get value() {
				return this.editing ? this.draft!.value : saved();
			},
			set value(v: string) {
				if (this.draft && !this.editing) return; // parked: Review or Discard first
				if (!this.draft && !this.start()) return;
				drafts.edit(n, field, v);
			},
			get dirty() {
				const d = this.draft;
				return !!d && text(d.value) !== saved();
			},
			get canSave() {
				// A title can't be empty; a description can be cleared.
				return this.dirty && (field === 'body' || !!text(this.draft!.value));
			},
			/** The saved value, when it changed elsewhere since editing began: Save becomes an explicit Replace. */
			get theirs() {
				const d = this.draft;
				const s = saved();
				return d && s !== d.base && s !== text(d.value) ? s : undefined;
			},
			/** Not kept across a reload (too big, or no storage), and why. */
			get unkept() {
				return this.draft ? unkept.get(editForm(n, field)) : undefined;
			},
			/** Compare a restored draft with the field, once its value is known. */
			resolve() {
				const d = this.draft;
				if (!d?.restored || !loaded()) return;
				const s = saved();
				const id = n;
				untrack(() => {
					if (s === text(d.value)) return drafts.close(id, field); // already saved, here or elsewhere
					d.restored = false;
					d.parked = s !== d.base;
				});
			},
			start() {
				if (!board.canWrite || !t || !loaded()) return;
				return drafts.open(n, field, saved());
			},
			cancel() {
				if (field === 'body') overLimit = null;
				drafts.close(n, field);
			},
			/** Carry on from the draft over the field's current value (Review → Edit my version). */
			rebase() {
				drafts.rebase(n, field, saved());
			},
			/** Blur: a clean draft leaves edit mode; a dirty one stays until Save or Cancel. */
			leave() {
				const id = n;
				// A press elsewhere blurs the field at mousedown. Closing now would
				// collapse the edit bar and move what that click is aimed at before
				// it lands, so a clean draft waits for the button's release.
				if (pointerHeld) addEventListener('pointerup', () => setTimeout(() => closeIfClean(id)), { once: true, capture: true });
				else closeIfClean(id);
			},
			/**
			 * Save; `replace` overwrites a field that changed since the draft began, and only then.
			 * Returns false when the description is over the server's limit: measured here, once,
			 * never per keystroke, and refused before the optimistic patch would render it.
			 */
			save(replace = false): boolean {
				const d = this.draft;
				if (!d) return true;
				if (!this.dirty) {
					drafts.close(n, field);
					return true;
				}
				if (!this.canSave) return true;
				// Re-check the base now: a stale draft never silently clobbers a newer edit.
				if (saved() !== d.base && !replace) return true;
				const id = n;
				if (field === 'body') {
					if (bodyTooBig(d.value)) {
						overLimit = d; // keep the draft and the editor; the hint shows until the next submit
						return false;
					}
					overLimit = null;
				}
				drafts.close(id, field);
				board.patch(id, field === 'title' ? { title: text(d.value) } : { body: d.value }).then((ok) => {
					// A failed save (a version conflict, say) keeps the draft for the user to resolve.
					if (!ok && !drafts.get(id, field)) drafts.restore(id, field, d);
				});
				return true;
			},
			keydown(e: KeyboardEvent) {
				const el = e.currentTarget as HTMLElement;
				if (e.key === 'Escape') {
					// Esc cancels this field's edit only: it must not also close the panel or the full view.
					// Only an open edit: a parked draft is discarded from its banner, and read-only discards nothing.
					e.preventDefault();
					e.stopPropagation();
					if (this.editing) this.cancel();
					el.blur();
				} else if (e.key === 'Enter' && (field === 'title' || e.metaKey || e.ctrlKey)) {
					// The title is one line: every Enter saves. The description takes ⌘/Ctrl.
					e.preventDefault();
					if (this.dirty && !this.canSave) return; // an empty title: stay and fix it
					if (this.theirs !== undefined) return; // changed elsewhere: only the Replace button overwrites
					if (!this.save()) return; // over the size limit: stay in the editor
					el.blur();
				}
			}
		};
	}
	type Editor = ReturnType<typeof editor>;
	// Capture phase: a target that stops propagation can't hide the press.
	let pointerHeld = false;
	$effect(() => {
		const down = () => (pointerHeld = true);
		const up = () => (pointerHeld = false);
		addEventListener('pointerdown', down, true);
		addEventListener('pointerup', up, true);
		addEventListener('pointercancel', up, true);
		return () => {
			removeEventListener('pointerdown', down, true);
			removeEventListener('pointerup', up, true);
			removeEventListener('pointercancel', up, true);
		};
	});
	const titleEd = editor('title');
	const bodyEd = editor('body');
	/** The description draft whose last save was refused as over the size limit; a new draft starts without the hint. */
	let overLimit = $state<Draft | null>(null);
	$effect(() => {
		titleEd.resolve();
		bodyEd.resolve();
	});
	let reviewing = $state<Editor | null>(null);
	/** Close Review, then act on the editor it showed. */
	function settle(act: (ed: Editor) => void) {
		const ed = reviewing;
		reviewing = null;
		if (ed) act(ed);
	}

	// The description shows rendered markdown; writers switch to the raw text to edit it.
	let bodyEl = $state<HTMLTextAreaElement | null>(null);
	async function editBody() {
		if (!bodyEd.start()) return;
		await tick();
		bodyEl?.focus();
	}

	let tab = $state<'comments' | 'history'>('comments');
	let comments = $state.raw<Comment[]>([]);
	let history = $state.raw<Change[]>([]);
	let attachments = $state.raw<Attachment[]>([]);
	let links = $state.raw<Link[]>([]);
	// The comment being written: per ticket, kept across a reload until posted or discarded.
	const draft = $derived(drafts.comment(n));
	let posting = $state(false);

	$effect(() => {
		void board.activity.get(n);
		const id = n;
		board.backend.comments(id).then((c) => id === n && (comments = c));
		board.backend.history(id).then((h) => id === n && (history = h));
		board.backend.extras(id).then((x) => {
			if (id !== n) return;
			attachments = x.attachments;
			links = x.links;
		});
	});

	let fileInput = $state<HTMLInputElement | null>(null);
	let uploading = $state(false);
	async function upload() {
		const files = [...(fileInput?.files ?? [])];
		if (fileInput) fileInput.value = '';
		if (!files.length || uploading) return;
		uploading = true;
		await board.attach(n, files);
		uploading = false;
	}

	function size(b: number) {
		if (b < 1024) return `${b} B`;
		if (b < 1024 * 1024) return `${(b / 1024).toFixed(1)} KiB`;
		return `${(b / 1024 / 1024).toFixed(1)} MiB`;
	}

	async function post() {
		const id = n;
		const text = draft;
		if (!text.trim() || posting) return;
		posting = true;
		try {
			await board.backend.addComment(id, text);
			// Text typed while it posted is a new draft: keep it.
			if (drafts.comment(id) === text) drafts.setComment(id, '');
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
	let doomedAttachment = $state<Attachment | null>(null);

	async function removeAttachment() {
		const a = doomedAttachment;
		if (!a || !(await board.removeAttachment(n, a.id))) return false;
		attachments = attachments.filter((x) => x.id !== a.id);
		return true;
	}

	async function deleteComment() {
		const c = doomedComment;
		if (!c || !(await board.deleteComment(n, c.id))) return false;
		comments = comments.filter((x) => x.id !== c.id);
		return true;
	}

	const PRIORITY_NAMES = ['urgent', 'high', 'normal', 'low'];
	async function copyLink() {
		try {
			await navigator.clipboard.writeText(`${location.origin}/tickets/${fmtId(n)}`);
			toast.success('Link copied');
		} catch {
			toast.error('Could not copy the link');
		}
	}

	const field = 'grid grid-cols-[104px_minmax(0,1fr)] items-start gap-3 py-1.5';
	const key = 'pt-1 text-[12.5px] text-muted-ink';
	const iconBtn = 'rounded p-1.5 text-muted-ink hover:bg-accent hover:text-ink';
</script>

{#if t}
	{#if phone}
		{@render phoneHead()}
	{:else}
		<header class="flex h-12 shrink-0 items-center gap-2 border-b border-hairline px-4">
			<span class="h-3.5 w-[3px] rounded-full" style:background="var(--cat-{status?.category})"></span>
			<TicketId {n} class="font-medium" />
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
	{/if}

	{#snippet titleBlock()}
		{#if crumbs.length}
			<nav class="mb-1 flex flex-wrap items-center gap-x-1 px-1.5 text-[12.5px] text-muted-ink" aria-label="Epics this ticket is in">
				{#each crumbs as c (c)}
					<button class="inline-flex max-w-56 items-center gap-1 hover:text-ink" onclick={() => board.openTicket(c)}>
						<Layers class="size-3.5 shrink-0" />
						<TicketId n={c} class="shrink-0" />
						<span class="truncate">{board.tickets.get(c)?.title}</span>
					</button>
					<ChevronRight class="size-3.5 shrink-0" />
				{/each}
			</nav>
		{/if}
		<textarea
			readonly={!board.canWrite || titleEd.parked}
			bind:value={() => titleEd.value, (v) => (titleEd.value = v)}
			rows="1"
			onblur={() => titleEd.leave()}
			onkeydown={(e) => titleEd.keydown(e)}
			class="w-full resize-none rounded-md border border-transparent bg-transparent px-1.5 py-1 [field-sizing:content] text-[19px] leading-snug font-semibold hover:border-hairline focus:border-signal focus:outline-none"
			class:!border-signal={titleEd.editing}
			aria-label="Title"
		></textarea>
		{#if titleEd.editing}<div class="px-1.5">{@render editBar(titleEd)}</div>{:else if titleEd.parked}<div class="px-1.5">{@render parkedBar(titleEd)}</div>{/if}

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

	{#snippet relations()}
		<div class={field}>
			<span class={key}>Depends on</span>
			<div class="flex flex-col gap-1">
				{#each t.depends_on ?? [] as d (d)}
					{@const dt = board.tickets.get(d)}
					{@const ds = dt ? board.statusById.get(dt.status_id) : undefined}
					<div class="group flex items-center gap-2 rounded-md px-1.5 py-1 hover:bg-accent/60">
						<span class="size-2 shrink-0 rounded-full" style:background="var(--cat-{ds?.category})" title={ds ? statusLabel(ds) : ''}></span>
						<button class="tnum shrink-0 text-muted-ink hover:text-ink hover:underline" onclick={() => board.openTicket(d)}><TicketId n={d} /></button>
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
							onclick={() => board.openTicket(d)}><TicketId n={d} />{#if other}<Layers class="size-3" />{/if}</button
						>
					{/each}
					{#if dependents.length > 12}<span class="text-[12.5px] text-muted-ink">and {dependents.length - 12} more</span>{/if}
				</div>
			</div>
		{/if}

		{#if links.length}
			<div class={field}>
				<span class={key}>Links</span>
				<div class="flex min-w-0 flex-col gap-1 pt-1">
					{#each links as l (l.type + (l.url ?? l.id))}
						{@const ln = parseId(l.id)}
						<div class="flex min-w-0 items-center gap-1.5 text-[12.5px]">
							<span class="shrink-0 text-muted-ink">{l.type}</span>
							{#if l.url}
								<a href={l.url} target="_blank" rel="noopener noreferrer" title={l.url} class="min-w-0 truncate hover:underline">{l.url}</a>
							{:else if ln}
								<button class="tnum text-muted-ink hover:text-ink hover:underline" onclick={() => board.openTicket(ln)}><TicketId n={ln} /></button>
							{/if}
						</div>
					{/each}
				</div>
			</div>
		{/if}

		<div class="{field} text-[12.5px] text-muted-ink">
			<span>Created</span>
			<span>{new Date(t.created_at).toLocaleString()}, last changed {ago(t.updated_at, board.now) === 'now' ? 'just now' : `${ago(t.updated_at, board.now)} ago`}</span>
		</div>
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
				<div class="inline-flex w-fit rounded-md border border-hairline p-0.5 brut:p-0" role="radiogroup" aria-label="Priority">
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
				<AssigneePicker value={t.assignee} onchange={(p) => board.patch(n, { assignee: p })} />
			</div>

			{#if t.reporter}
				<div class={field}>
					<span class={key}>Reporter</span>
					<span class="inline-flex h-8 items-center gap-1 px-2"
						>{board.nameOf(t.reporter)}{#if board.nameOf(t.reporter) !== t.reporter}<span class="text-[11.5px] text-muted-ink">{t.reporter}</span>{/if}</span
					>
				</div>
			{/if}

			<div class={field}>
				<span class={key}>Labels</span>
				<div class="flex flex-wrap items-center gap-1">
					{#each labelList as l (l.id)}
						{@const on = board.labelFilter.includes(l.id)}
						<span class="inline-flex h-6 items-center gap-1 rounded-full brut:rounded-none bg-muted pr-1 pl-2 text-[12px]" class:ring-1={on} class:ring-ink={on}>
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
						<LabelPicker pinnable value={labelNames} onchange={(names) => board.patch(n, { labels: names })} />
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
							<button class="tnum shrink-0 text-muted-ink hover:text-ink hover:underline" onclick={() => board.openTicket(t.parent!)}><TicketId n={t.parent} /></button>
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

			{@render relations()}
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
					<TicketId n={x} class="shrink-0 text-[12px] text-muted-ink" />
					<span class="min-w-0 flex-1 truncate">{r.title}</span>
					{#if r.parent && r.parent !== n}
						<span class="tnum inline-flex shrink-0 items-center gap-0.5 text-[11.5px] text-muted-ink" title="In {board.tickets.get(r.parent)?.title ?? ''}">
							<Layers class="size-3" /><TicketId n={r.parent} />
						</span>
					{/if}
					<span class="shrink-0 text-[12px] {s.cls}" title={s.title}>{s.text}{#if s.waits}&nbsp;<TicketId n={s.waits} />{#if s.more}&nbsp;+{s.more}{/if}{/if}</span>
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

	{#snippet editBar(ed: Editor)}
		<!-- Shared by the title and the description while either holds a draft. -->
		{#if ed.theirs !== undefined}
			<div class="mt-1.5 rounded-md bg-muted px-3 py-2 text-[12.5px]">
				<p class="text-muted-ink">Changed elsewhere since you started editing. Replace overwrites it; {ed.draft?.from ? 'Discard' : 'Cancel'} keeps it:</p>
				<p class="mt-1 max-h-32 overflow-y-auto whitespace-pre-wrap">{ed.theirs}</p>
			</div>
		{/if}
		<div class="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[12px]">
			{#if ed.dirty}
				<span class="inline-flex items-center gap-1 font-medium text-signal"
					><PencilLine class="size-3.5" />Unsaved draft{#if ed.draft?.from}{` · from ${when(ed.draft.from)}`}{/if}</span
				>
			{/if}
			{#if overLimit === ed.draft}
				<span class="text-destructive" role="alert">{BODY_LIMIT_HINT}</span>
			{/if}
			{#if ed.unkept}
				<span class="text-expiring">{ed.unkept === 'too-big' ? 'Too large to keep across a reload' : 'Browser storage unavailable: lost on reload'}</span>
			{/if}
			<span class="text-muted-ink">⌘↵ to save · Esc to cancel</span>
			<div class="ml-auto flex gap-2">
				<Button size="sm" variant="outline" onclick={() => ed.cancel()}>{ed.draft?.from ? 'Discard' : 'Cancel'}</Button>
				{#if ed.theirs !== undefined}
					<Button size="sm" disabled={!ed.canSave} onclick={() => ed.save(true)}>Replace</Button>
				{:else}
					<Button size="sm" disabled={!ed.canSave} onclick={() => ed.save()}>Save</Button>
				{/if}
			</div>
		</div>
	{/snippet}

	{#snippet parkedBar(ed: Editor)}
		<!-- A restored draft whose field changed since: never opened over the newer value. -->
		<div class="mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1.5 rounded-md border border-signal/40 bg-muted px-3 py-2 text-[12.5px]" role="status">
			<PencilLine class="size-3.5 shrink-0 text-signal" />
			<span class="min-w-0 flex-1"
				>You have an unsaved edit from {when(ed.draft?.from ?? 0)}, made before this {ed.field === 'title' ? 'title' : 'description'} changed.{#if overLimit === ed.draft}
					<span class="text-destructive" role="alert">{BODY_LIMIT_HINT}</span>{/if}</span
			>
			<div class="flex gap-2">
				<Button size="sm" variant="outline" onclick={() => ed.cancel()}>Discard</Button>
				<Button size="sm" onclick={() => (reviewing = ed)}>Review</Button>
			</div>
		</div>
	{/snippet}

	{#snippet descriptionBlock()}
		<div class="mt-5 mb-1.5 flex items-center">
			<h3 class="text-[13px] font-semibold">Description</h3>
			{#if board.canWrite && bodyLoaded && !bodyEd.draft && t.body}
				<button class="ml-auto text-[12.5px] text-muted-ink hover:text-ink" onclick={editBody}>Edit</button>
			{/if}
		</div>
		{#if bodyEd.parked}{@render parkedBar(bodyEd)}<div class="mt-2"></div>{/if}
		{#if bodyEd.editing}
			<textarea
				bind:this={bodyEl}
				bind:value={() => bodyEd.value, (v) => (bodyEd.value = v)}
				onblur={() => bodyEd.leave()}
				onkeydown={(e) => bodyEd.keydown(e)}
				placeholder="Add the spec an agent needs to do this work. Markdown works."
				rows="10"
				class="w-full resize-y rounded-md border border-signal bg-transparent px-3 py-2 font-mono text-[12.5px] leading-relaxed focus:outline-none"
			></textarea>
			{@render editBar(bodyEd)}
		{:else if !bodyLoaded}
			<p class="text-[13.5px] text-muted-ink">Loading...</p>
		{:else if t.body}
			<Markdown text={t.body} class="text-[13.5px] leading-relaxed" />
		{:else if board.canWrite && !bodyEd.draft}
			<button
				class="w-full rounded-md border border-dashed border-hairline px-3 py-3 text-left text-[13.5px] text-muted-ink hover:border-muted-ink/40 hover:text-ink"
				onclick={editBody}>Add the spec an agent needs to do this work.</button
			>
		{:else}
			<p class="text-[13.5px] text-muted-ink">No description.</p>
		{/if}
	{/snippet}

	{#snippet attachmentsBlock()}
		{#if attachments.length || board.canWrite}
			<div class="mt-5 mb-1.5 flex items-center">
				<h3 class="text-[13px] font-semibold">Attachments</h3>
				{#if board.canWrite}
					<button
						class="ml-auto inline-flex items-center gap-1 text-[12.5px] text-muted-ink hover:text-ink disabled:opacity-50"
						disabled={uploading}
						onclick={() => fileInput?.click()}><Paperclip class="size-3.5" />{uploading ? 'Uploading...' : 'Attach file'}</button
					>
					<input bind:this={fileInput} type="file" multiple class="hidden" aria-label="Attach files" onchange={upload} />
				{/if}
			</div>
			<ul class="flex flex-col">
				{#each attachments as a (a.id)}
					<li class="flex items-center gap-2 py-1 text-[13px]">
						<Paperclip class="size-3.5 shrink-0 text-muted-ink" />
						<a href={board.backend.attachmentURL(n, a.id)} download={a.name} class="min-w-0 truncate hover:underline">{a.name}</a>
						<span class="tnum shrink-0 text-[12px] text-muted-ink">{size(a.size)}</span>
						<span class="ml-auto shrink-0 text-[12px] text-muted-ink"
							><span class:text-signal={board.isAgent(a.author)}>{a.author}</span> · {ago(a.created_at, board.now)}</span
						>
						{#if board.canWrite}
							<button class={iconBtn} aria-label="Remove {a.name}" onclick={() => (doomedAttachment = a)}><Trash2 class="size-3.5" /></button>
						{/if}
					</li>
				{/each}
			</ul>
		{/if}
	{/snippet}

	{#snippet composer()}
	<div class="mt-4">
		<Textarea
			bind:value={() => draft, (v) => drafts.setComment(n, v)}
			rows={3}
			placeholder="Leave a note for the next agent or person"
			onkeydown={(e) => {
				if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) post();
			}}
		/>
		<div class="mt-2 flex items-center justify-end gap-3 text-[12px] text-muted-ink">
			{#if unkept.get(commentForm(n))}<span class="mr-auto text-expiring"
					>{unkept.get(commentForm(n)) === 'too-big' ? 'Too large to keep across a reload' : 'Browser storage unavailable: lost on reload'}</span
				>{/if}
			<span>⌘↵ to post</span>
			{#if draft}<Button size="sm" variant="outline" onclick={() => drafts.setComment(n, '')}>Discard</Button>{/if}
			<Button size="sm" disabled={!draft.trim() || posting} onclick={post}>Comment</Button>
		</div>
	</div>
	{/snippet}

	{#snippet activityBlock(pinned = false)}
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
							{#if c.outcome}
								<!-- The author's stage result (T-224): a report to whoever drives the ticket. -->
								<Badge variant={c.outcome === 'failed' ? 'destructive' : 'outline'} title="Stage outcome">{c.outcome}</Badge>
							{/if}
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
			{#if board.canWrite && !pinned}
			{@render composer()}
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

	{#snippet phoneHead()}
		<!-- Phone (T-166): status (opens "Move to…"), id, open as a page, more. -->
		<div class="flex shrink-0 items-center gap-2 px-4 pt-1 pb-1">
			<button
				class="flex h-[34px] items-center gap-1.5 rounded-full brut:rounded-none border border-signal/30 bg-signal-wash pr-2.5 pl-2.5 text-[14px] font-semibold text-signal disabled:opacity-100"
				disabled={!board.canWrite}
				onclick={() => (phoneUi.move = n)}
				aria-label="Status: {status ? statusLabel(status) : ''}{board.canWrite ? '. Move to another status' : ''}"
			>
				<span class="size-2 rounded-full" style:background="var(--cat-{status?.category})"></span>
				{status ? statusLabel(status) : ''}
				{#if board.canWrite}<ChevronDown class="size-3.5" />{/if}
			</button>
			<TicketId {n} class="text-[14px] text-muted-ink" />
			{#if board.pending.has(n)}<span class="text-[12px] text-signal">Saving...</span>{/if}
			<span class="flex-1"></span>
			{#if phone === 'sheet'}
				<button class="grid size-10 place-items-center text-muted-ink" onclick={() => board.openTicket(n, 'full')} aria-label="Open as a page">
					<Maximize class="size-[19px]" />
				</button>
			{/if}
			<DropdownMenu.Root>
				<DropdownMenu.Trigger class="grid size-10 place-items-center text-muted-ink" aria-label="More actions">
					<Ellipsis class="size-5" />
				</DropdownMenu.Trigger>
				<DropdownMenu.Content align="end" class="w-52">
					<DropdownMenu.Item onclick={copyLink}><Link2 class="size-4" /> Copy link</DropdownMenu.Item>
					{#if board.isAdmin}
						<DropdownMenu.Item class="text-destructive" onclick={() => (confirmDelete = true)}><Trash2 class="size-4" /> Delete ticket</DropdownMenu.Item>
					{/if}
				</DropdownMenu.Content>
			</DropdownMenu.Root>
		</div>
	{/snippet}

	{#snippet phoneFields()}
		{@const tile = 'flex min-h-[58px] w-full min-w-0 flex-col items-start gap-0.5 rounded-[10px] border border-hairline bg-surface px-3 py-2 text-left'}
		{#if t.lease}
			<div class="mt-3 rounded-xl bg-signal-wash px-3.5 py-3">
				<LeaseBar {n} lease={t.lease} />
				<div class="mt-2 flex items-center text-[13px] text-muted-ink">
					{ago(t.lease.acquired_at, board.now) === 'now' ? 'Claimed just now' : `Claimed ${ago(t.lease.acquired_at, board.now)} ago`}
					{#if board.canWrite}
						<button class="ml-auto h-8 font-semibold text-ink" onclick={() => board.release(n)}>Release</button>
					{/if}
				</div>
			</div>
		{/if}
		<div class="mt-3 grid grid-cols-2 gap-2">
			{#snippet tileBody(label: string, value: string, muted = false)}
				<span class="text-[13px] text-muted-ink">{label}</span>
				<span class="w-full truncate text-[15px] font-semibold" class:text-muted-ink={muted} class:font-normal={muted}>{value}</span>
			{/snippet}
			{#if board.canWrite}
				<Popover.Root>
					<Popover.Trigger class={tile} aria-label="Priority: P{t.priority}">
						<span class="text-[13px] text-muted-ink">Priority</span>
						<span class="flex items-center gap-1.5 text-[15px] font-semibold"><PriorityGlyph p={t.priority} />P{t.priority}, {PRIORITY_NAMES[t.priority]}</span>
					</Popover.Trigger>
					<Popover.Content class="w-56 p-1" align="start">
						<div role="radiogroup" aria-label="Priority">
							{#each PRIORITIES as p (p)}
								<button
									role="radio"
									aria-checked={t.priority === p}
									class="flex h-11 w-full items-center gap-2 rounded-md px-2 text-left text-[15px] aria-checked:font-semibold"
									onclick={() => board.patch(n, { priority: p })}
								>
									<PriorityGlyph {p} />P{p}, {PRIORITY_NAMES[p]}
								</button>
							{/each}
						</div>
					</Popover.Content>
				</Popover.Root>
				<AssigneePicker value={t.assignee} onchange={(p) => board.patch(n, { assignee: p })} triggerClass={tile}>
					{#snippet trigger()}{@render tileBody('Assignee', t.assignee ? board.nameOf(t.assignee) : 'Unassigned', !t.assignee)}{/snippet}
				</AssigneePicker>
				<TicketPicker
					exclude={[...board.descendants(n), ...(t.parent ? [t.parent] : [])]}
					placeholder="Find the epic by ID or title"
					onpick={(p) => board.patch(n, { parent: p })}
					triggerClass={tile}
				>
					{#snippet trigger()}{@render tileBody('Epic', t.parent ? (board.tickets.get(t.parent)?.title ?? fmtId(t.parent)) : 'None', !t.parent)}{/snippet}
				</TicketPicker>
				<LabelPicker pinnable value={labelNames} onchange={(names) => board.patch(n, { labels: names })} triggerClass={tile}>
					{#snippet trigger()}{@render tileBody('Labels', labelNames.join(', ') || 'None', !labelNames.length)}{/snippet}
				</LabelPicker>
			{:else}
				<div class={tile}><span class="text-[13px] text-muted-ink">Priority</span><span class="flex items-center gap-1.5 text-[15px] font-semibold"><PriorityGlyph p={t.priority} />P{t.priority}, {PRIORITY_NAMES[t.priority]}</span></div>
				<div class={tile}>{@render tileBody('Assignee', t.assignee ? board.nameOf(t.assignee) : 'Unassigned', !t.assignee)}</div>
				<div class={tile}>{@render tileBody('Epic', t.parent ? (board.tickets.get(t.parent)?.title ?? fmtId(t.parent)) : 'None', !t.parent)}</div>
				<div class={tile}>{@render tileBody('Labels', labelNames.join(', ') || 'None', !labelNames.length)}</div>
			{/if}
		</div>
		{#if t.parent && board.canWrite}
			<button class="mt-1 h-9 text-[13px] text-muted-ink" onclick={() => board.patch(n, { parent: 0 })}>Remove from {fmtId(t.parent)}</button>
		{/if}
		<div class="mt-2 text-[14px]">
			{#if t.reporter}
				<div class={field}><span class={key}>Reporter</span><span class="pt-0.5">{board.nameOf(t.reporter)}</span></div>
			{/if}
			{@render relations()}
		</div>
	{/snippet}

	{#snippet phoneComposer()}
		<!-- Pinned at the bottom (T-166): the comment box and "Move to…". -->
		<div class="flex items-end gap-2">
			<textarea
				bind:value={() => draft, (v) => drafts.setComment(n, v)}
				rows="1"
				aria-label="Comment"
				placeholder="Add a comment"
				class="max-h-32 min-h-11 min-w-0 flex-1 resize-none rounded-[22px] border border-hairline bg-transparent px-4 py-[10px] [field-sizing:content] text-[16px] leading-snug placeholder:text-muted-ink focus:border-signal focus:outline-none"
			></textarea>
			{#if draft.trim()}
				<button class="h-11 shrink-0 rounded-[22px] bg-signal px-4 text-[15px] font-semibold text-primary-foreground disabled:opacity-60" disabled={posting} onclick={post}>Post</button>
			{:else}
				<button class="h-11 shrink-0 rounded-[22px] bg-primary px-4 text-[15px] font-semibold text-primary-foreground" onclick={() => (phoneUi.move = n)}>Move to…</button>
			{/if}
		</div>
		{#if unkept.get(commentForm(n))}
			<p class="mt-1 text-[12px] text-expiring">{unkept.get(commentForm(n)) === 'too-big' ? 'Too large to keep across a reload' : 'Browser storage unavailable: lost on reload'}</p>
		{/if}
	{/snippet}

	{#if phone}
		<div class="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 pt-1 pb-6">
			{@render titleBlock()}
			{@render phoneFields()}
			{@render planBlock()}
			{@render descriptionBlock()}
			{@render attachmentsBlock()}
			{@render activityBlock(true)}
		</div>
		{#if board.canWrite}
			<div class="shrink-0 border-t border-hairline bg-surface px-4 pt-2.5 pb-[max(14px,env(safe-area-inset-bottom))]">
				{@render phoneComposer()}
			</div>
		{/if}
	{:else if view === 'panel'}
		<div class="min-h-0 flex-1 overflow-y-auto px-5 pt-4 pb-8">
			{@render titleBlock()}
			{@render fieldsBlock()}
			{@render planBlock()}
			{@render descriptionBlock()}
			{@render attachmentsBlock()}
			{@render activityBlock()}
		</div>
	{:else}
		<div class="min-h-0 flex-1 overflow-y-auto">
			<div class="grid gap-x-8 px-6 pt-5 pb-10 md:grid-cols-[minmax(0,1fr)_minmax(300px,380px)]">
				<div class="min-w-0">
					{@render titleBlock()}
					{@render planBlock()}
					{@render descriptionBlock()}
					{@render attachmentsBlock()}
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
	<ConfirmDialog
		bind:open={() => doomedAttachment !== null, (o) => !o && (doomedAttachment = null)}
		title="Remove {doomedAttachment?.name ?? 'this attachment'}?"
		description="This removes the file from {fmtId(n)}."
		confirmLabel="Remove attachment"
		onconfirm={removeAttachment}
	/>
	{#if reviewing?.draft}
		{@const ed = reviewing}
		<DraftReview
			open={true}
			label={ed.field === 'title' ? 'title' : 'description'}
			current={ed.saved}
			draft={ed.draft!}
			onclose={() => (reviewing = null)}
			onreplace={() => settle((e) => e.save(true))}
			onedit={() =>
				settle(async (e) => {
					e.rebase();
					if (e.field === 'body') {
						await tick();
						bodyEl?.focus();
					}
				})}
			ondiscard={() => settle((e) => e.cancel())}
		/>
	{/if}
{/if}
