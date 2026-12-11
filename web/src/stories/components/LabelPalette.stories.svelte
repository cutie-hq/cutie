<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { LABEL_COLORS, type BlockPattern } from '$lib/labelColors';
	import LabelBlock from '$lib/components/LabelBlock.svelte';

	/*
	 * The label value palette (`--label-0..11`, app.css) as the Agent View uses
	 * it: tiny pixel blocks whose fill is an area value and whose pattern is a
	 * kind (feature solid, bug black centre, docs white centre, chore checker,
	 * perf lit top). Each colour shows its five patterns at the real size on the
	 * theme's ground and surface and on the black belt, then zoomed 3×, with
	 * its ratios. Every ratio is read from the computed tokens:
	 * - ground, surface: the block against the page (3:1, WCAG 1.4.11);
	 * - black, white: the bug and docs centres against the fill (3:1);
	 * - lit: the chore checker and perf half (50% white) against the fill (1.5:1).
	 * One story per theme and mode: Classic's tokens hang off <html>, so one
	 * page can't show both.
	 */
	const { Story } = defineMeta({ title: 'Components/Label palette', parameters: { layout: 'fullscreen' } });

	const NAMES = ['sky', 'moss', 'lilac', 'ochre', 'indigo', 'green', 'brown', 'cyan', 'magenta', 'blue', 'teal', 'berry'];
	const PATTERNS: BlockPattern[] = ['solid', 'black-centre', 'white-centre', 'checker', 'lit-top'];
	const TOKENS = [...Array.from({ length: LABEL_COLORS }, (_, i) => `--label-${i}`), '--label-none'];
	const BELT = '#000';

	type RGB = [number, number, number];

	function parseRgb(css: string): RGB {
		const m = css.match(/[\d.]+/g) ?? [];
		return [Number(m[0] ?? 0), Number(m[1] ?? 0), Number(m[2] ?? 0)];
	}

	function luminance([r, g, b]: RGB): number {
		const lin = (v: number) => {
			const c = v / 255;
			return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
		};
		return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
	}

	function contrast(a: RGB, b: RGB): number {
		const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p);
		return (x + 0.05) / (y + 0.05);
	}

	/** 50% white over c, composited as the browser does (in sRGB). */
	const lit = (c: RGB): RGB => c.map((v) => (v + 255) / 2) as RGB;
	const hex = (c: RGB) => '#' + c.map((v) => Math.round(v).toString(16).padStart(2, '0')).join('');

	type Row = { hex: string; ground: number; surface: number; black: number; white: number; lit: number };
	const CHECKS: { key: keyof Omit<Row, 'hex'>; bar: number }[] = [
		{ key: 'ground', bar: 3 },
		{ key: 'surface', bar: 3 },
		{ key: 'black', bar: 3 },
		{ key: 'white', bar: 3 },
		{ key: 'lit', bar: 1.5 }
	];
</script>

<script lang="ts">
	let probe = $state<HTMLDivElement>();
	let rows = $state<Row[]>([]);
	let grounds = $state({ ground: '', surface: '' });

	function measure() {
		if (!probe) return;
		const bg = (el: Element) => parseRgb(getComputedStyle(el).backgroundColor);
		const [g, s, ...fills] = [...probe.children].map(bg);
		grounds = { ground: hex(g), surface: hex(s) };
		rows = fills.map((c) => ({
			hex: hex(c),
			ground: contrast(c, g),
			surface: contrast(c, s),
			black: contrast(c, [0, 0, 0]),
			white: contrast(c, [255, 255, 255]),
			lit: contrast(lit(c), c)
		}));
	}

	// The theme decorators set <html>'s class and data-theme; re-measure when they change.
	$effect(() => {
		measure();
		const mo = new MutationObserver(measure);
		mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'data-theme'] });
		return () => mo.disconnect();
	});

	const cell = 'padding: 6px 10px; white-space: nowrap';
</script>

{#snippet blocks(token: string, size: number)}
	<span style="display: inline-flex; gap: {size > 20 ? 8 : 4}px">
		{#each PATTERNS as pattern (pattern)}
			<LabelBlock fill="var({token})" {pattern} {size} />
		{/each}
	</span>
{/snippet}

{#snippet palette()}
	<div bind:this={probe} aria-hidden="true" style="display: none">
		<div style="background: var(--ground)"></div>
		<div style="background: var(--surface)"></div>
		{#each TOKENS as token (token)}
			<div style="background: var({token})"></div>
		{/each}
	</div>
	<div style="min-height: 100vh; padding: 20px; background: var(--ground); color: var(--ink); font-family: var(--app-mono); font-size: 12px">
		<p style="margin: 0 0 4px; font-weight: 600">
			blocks: {PATTERNS.join(' · ')} — 14 px, then 3×
		</p>
		<p style="margin: 0 0 14px; color: var(--muted-ink)">
			ratios: ground ≥ 3, surface ≥ 3, black centre ≥ 3, white centre ≥ 3, lit (chore, perf) ≥ 1.5
		</p>
		<table style="border-collapse: collapse">
			<thead>
				<tr style="text-align: left; color: var(--muted-ink)">
					<th style={cell}>token</th>
					<th style={cell}></th>
					<th style={cell}></th>
					<th style={cell}>--ground {grounds.ground}</th>
					<th style={cell}>--surface {grounds.surface}</th>
					<th style={cell}>belt {BELT}</th>
					<th style={cell}>3× on --ground</th>
					{#each CHECKS as c (c.key)}
						<th style={cell}>{c.key}</th>
					{/each}
				</tr>
			</thead>
			<tbody>
				{#each TOKENS as token, i (token)}
					{@const r = rows[i]}
					<tr>
						<td style={cell}>{token}</td>
						<td style="{cell}; color: var(--muted-ink)">{NAMES[i] ?? 'neutral'}</td>
						<td style={cell}>{r?.hex ?? ''}</td>
						<td style={cell}>{@render blocks(token, 14)}</td>
						<td style="{cell}; background: var(--surface)">{@render blocks(token, 14)}</td>
						<td style="{cell}; background: {BELT}">{@render blocks(token, 14)}</td>
						<td style={cell}>{@render blocks(token, 42)}</td>
						{#each CHECKS as c (c.key)}
							<td style="{cell}; font-variant-numeric: tabular-nums">
								{#if r}{r[c.key].toFixed(2)}{r[c.key] >= c.bar ? ' ✓' : ' ✗'}{/if}
							</td>
						{/each}
					</tr>
				{/each}
			</tbody>
		</table>
	</div>
{/snippet}

<Story name="cutie light" globals={{ theme: 'light', board: '' }} asChild>{@render palette()}</Story>
<Story name="cutie dark" globals={{ theme: 'dark', board: '' }} asChild>{@render palette()}</Story>
<Story name="Classic light" globals={{ theme: 'light', board: 'classic' }} asChild>{@render palette()}</Story>
<Story name="Classic dark" globals={{ theme: 'dark', board: 'classic' }} asChild>{@render palette()}</Story>
