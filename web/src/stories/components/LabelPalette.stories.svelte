<script module lang="ts">
	import { defineMeta } from '@storybook/addon-svelte-csf';
	import { LABEL_COLORS } from '$lib/labelColors';

	/*
	 * The label value palette (`--label-0..11`, app.css): every swatch on the
	 * theme's ground and surface, with its contrast ratio against each (3:1 is
	 * the bar for non-text colour, WCAG 1.4.11). Ratios are read from the
	 * computed styles, so they are the shipped tokens'. One story per theme
	 * and mode: Classic's tokens hang off <html>, so one page can't show both.
	 */
	const { Story } = defineMeta({ title: 'Components/Label palette', parameters: { layout: 'fullscreen' } });

	const NAMES = ['rose', 'blue', 'olive', 'purple', 'teal', 'brown', 'violet', 'forest', 'cyan', 'wine', 'ochre', 'indigo'];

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

	const hex = (c: RGB) => '#' + c.map((v) => Math.round(v).toString(16).padStart(2, '0')).join('');
</script>

<script lang="ts">
	let probe = $state<HTMLDivElement>();
	let rows = $state<{ hex: string; ground: number; surface: number }[]>([]);
	let grounds = $state({ ground: '', surface: '' });

	function measure() {
		if (!probe) return;
		const bg = (el: Element) => parseRgb(getComputedStyle(el).backgroundColor);
		const [g, s, ...swatches] = [...probe.children].map(bg);
		grounds = { ground: hex(g), surface: hex(s) };
		rows = swatches.map((c) => ({ hex: hex(c), ground: contrast(c, g), surface: contrast(c, s) }));
	}

	// The theme decorators set <html>'s class and data-theme; re-measure when they change.
	$effect(() => {
		measure();
		const mo = new MutationObserver(measure);
		mo.observe(document.documentElement, { attributes: true, attributeFilter: ['class', 'data-theme'] });
		return () => mo.disconnect();
	});

	const ratio = (r: number) => `${r.toFixed(2)}:1 ${r >= 3 ? '✓' : '✗'}`;
</script>

{#snippet palette()}
	<div bind:this={probe} aria-hidden="true" style="display: none">
		<div style="background: var(--ground)"></div>
		<div style="background: var(--surface)"></div>
		{#each { length: LABEL_COLORS } as _, i (i)}
			<div style="background: var(--label-{i})"></div>
		{/each}
	</div>
	<div style="display: flex; min-height: 100vh; color: var(--ink); font-family: var(--app-mono); font-size: 12px">
		{#each ['ground', 'surface'] as const as on (on)}
			<div style="flex: 1; padding: 20px; background: var(--{on})">
				<p style="margin: 0 0 12px; font-weight: 600">on --{on} ({grounds[on]})</p>
				<table style="border-collapse: collapse">
					<tbody>
						{#each { length: LABEL_COLORS } as _, i (i)}
							<tr>
								<td style="padding: 3px 10px 3px 0">
									<div style="width: 44px; height: 22px; background: var(--label-{i})"></div>
								</td>
								<td style="padding: 3px 10px 3px 0">--label-{i}</td>
								<td style="padding: 3px 10px 3px 0; color: var(--muted-ink)">{NAMES[i]}</td>
								<td style="padding: 3px 10px 3px 0">{rows[i]?.hex ?? ''}</td>
								<td style="padding: 3px 0; font-variant-numeric: tabular-nums">{rows[i] ? ratio(rows[i][on]) : ''}</td>
							</tr>
						{/each}
					</tbody>
				</table>
			</div>
		{/each}
	</div>
{/snippet}

<Story name="cutie light" globals={{ theme: 'light', board: '' }} asChild>{@render palette()}</Story>
<Story name="cutie dark" globals={{ theme: 'dark', board: '' }} asChild>{@render palette()}</Story>
<Story name="Classic light" globals={{ theme: 'light', board: 'classic' }} asChild>{@render palette()}</Story>
<Story name="Classic dark" globals={{ theme: 'dark', board: 'classic' }} asChild>{@render palette()}</Story>
