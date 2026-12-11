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
