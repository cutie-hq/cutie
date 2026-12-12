// The agent avatar set (T-191): 50 hand-picked 8×8 sprites, one per agent
// identity, by the index the server gave it on its first lease. Each row is
// 8 cells: '.' empty, '#' body, 'o' eyes, 'm' mouth. The server's
// engine.Avatars must equal AVATARS (a Go test checks the file).
import sprites from './avatars.json';

export const AVATARS = sprites.length;

/** A sprite as SVG path data, one path per layer, in an 8×8 viewBox. */
export interface SpritePaths {
	body: string;
	eyes: string;
	mouth: string;
}

const cache = new Map<number, SpritePaths>();

/** Sprite `index`'s paths (built once), or undefined for an index outside the set. */
export function spritePaths(index: number): SpritePaths | undefined {
	const rows = sprites[index];
	if (!rows) return undefined;
	let p = cache.get(index);
	if (p) return p;
	p = { body: '', eyes: '', mouth: '' };
	rows.forEach((row, y) =>
		[...row].forEach((c, x) => {
			const cell = `M${x} ${y}h1v1h-1z`;
			if (c === '#') p!.body += cell;
			else if (c === 'o') p!.eyes += cell;
			else if (c === 'm') p!.mouth += cell;
		})
	);
	cache.set(index, p);
	return p;
}

/** A sprite drawn smooth (Classic): one rounded body and round eye and mouth dots, in the same 8×8 viewBox. */
export interface SmoothPaths {
	body: string;
	face: string;
}

/** The design's blur (σ, in cells), its alpha threshold (feColorMatrix 24a − 11), and samples per cell. */
const SIGMA = 0.45;
const LEVEL = 11 / 24;
const RES = 8;
/** erf, to about 1e-7 (Abramowitz and Stegun 7.1.26). */
function erf(x: number): number {
	const s = Math.sign(x);
	const t = 1 / (1 + 0.3275911 * Math.abs(x));
	return s * (1 - ((((1.061405429 * t - 1.453152027) * t + 1.421413741) * t - 0.284496736) * t + 0.254829592) * t * Math.exp(-x * x));
}
const smooth = new Map<number, SmoothPaths>();

/**
 * Sprite `index` melted into one soft shape (built once): every filled cell,
 * eyes and mouth included, blurred by a Gaussian and cut at the threshold,
 * so the outline rounds off and the face's holes close; the eyes and mouth
 * are then round dots. The blur is exact (a cell's blur is a product of erf
 * terms) and sampled RES times per cell; marching squares traces the cut.
 */
export function smoothPaths(index: number): SmoothPaths | undefined {
	const rows = sprites[index];
	if (!rows) return undefined;
	let p = smooth.get(index);
	if (p) return p;
	// cov[i][k]: how much of column (or row) k the blur spreads onto sample i.
	const N = 10 * RES; // samples span [-1, 9]: the blur fades out inside the margin
	const at = (i: number) => -1 + i / RES;
	const k2 = SIGMA * Math.SQRT2;
	const cov = Array.from({ length: N + 1 }, (_, i) => Array.from({ length: 8 }, (_, k) => (erf((at(i) - k) / k2) - erf((at(i) - k - 1) / k2)) / 2));
	const cells: [number, number][] = [];
	let face = '';
	rows.forEach((row, y) =>
		[...row].forEach((c, x) => {
			if (c === '.') return;
			cells.push([x, y]);
			if (c === 'o' || c === 'm') face += `M${x + 0.14} ${y + 0.5}a.36 .36 0 1 0 .72 0a.36 .36 0 1 0 -.72 0z`;
		})
	);
	const f = (i: number, j: number) => {
		let v = 0;
		for (const [x, y] of cells) v += cov[i][x] * cov[j][y];
		return v;
	};
	const F = Array.from({ length: N + 1 }, (_, j) => Array.from({ length: N + 1 }, (_, i) => f(i, j)));
	// Each crossing sits on a grid edge: id 2·(j·(N+1)+i) for the edge right of
	// sample (i, j), +1 for the one below it. Its point, and the two crossings
	// it is joined to (every cut is a closed loop).
	const pt = new Map<number, [number, number]>();
	const adj = new Map<number, number[]>();
	const cross = (i: number, j: number, down: boolean) => {
		const id = 2 * (j * (N + 1) + i) + (down ? 1 : 0);
		if (!pt.has(id)) {
			const a = F[j][i];
			const b = down ? F[j + 1][i] : F[j][i + 1];
			const t = (LEVEL - a) / (b - a);
			pt.set(id, down ? [at(i), at(j + t)] : [at(i + t), at(j)]);
		}
		return id;
	};
	const join = (u: number, v: number) => {
		adj.set(u, [...(adj.get(u) ?? []), v]);
		adj.set(v, [...(adj.get(v) ?? []), u]);
	};
	for (let j = 0; j < N; j++)
		for (let i = 0; i < N; i++) {
			const a = F[j][i] > LEVEL; // top left, then clockwise
			const b = F[j][i + 1] > LEVEL;
			const c = F[j + 1][i + 1] > LEVEL;
			const d = F[j + 1][i] > LEVEL;
			const top = a !== b ? cross(i, j, false) : -1;
			const right = b !== c ? cross(i + 1, j, true) : -1;
			const bottom = c !== d ? cross(i, j + 1, false) : -1;
			const left = a !== d ? cross(i, j, true) : -1;
			const hit = [top, right, bottom, left].filter((e) => e >= 0);
			if (hit.length === 2) join(hit[0], hit[1]);
			else if (hit.length === 4) {
				// A saddle: the centre decides which pair of corners the cut isolates.
				const m = (F[j][i] + F[j][i + 1] + F[j + 1][i + 1] + F[j + 1][i]) / 4 > LEVEL;
				if (a !== m) {
					join(top, left);
					join(right, bottom);
				} else {
					join(top, right);
					join(bottom, left);
				}
			}
		}
	const r = (v: number) => +v.toFixed(2);
	let body = '';
	const seen = new Set<number>();
	for (const start of adj.keys()) {
		if (seen.has(start)) continue;
		let prev = -1;
		let cur = start;
		body += 'M';
		do {
			seen.add(cur);
			const [x, y] = pt.get(cur)!;
			body += `${r(x)} ${r(y)} `;
			const [u, v] = adj.get(cur)!;
			const next = u === prev ? v : u;
			prev = cur;
			cur = next;
		} while (cur !== start);
		body = body.trimEnd() + 'Z';
	}
	p = { body, face };
	smooth.set(index, p);
	return p;
}
