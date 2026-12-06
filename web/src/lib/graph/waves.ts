/*
 * The longest dependency chain among a plan's open tickets (T-166, the phone
 * graph's "Longest chain"). Pure: type imports only, like layout.ts.
 *
 * `waves` is get_plan's layering (board.plan), so every open dependency
 * inside the set sits in an earlier wave and one pass in wave order is a
 * topological DP: len(n) = 1 + the longest len among its in-set deps.
 */
export function longestChain(waves: number[][], deps: (n: number) => readonly number[]): number[] {
	const len = new Map<number, number>();
	const prev = new Map<number, number>();
	let end: number | undefined;
	let best = 0;
	for (const wave of waves)
		for (const n of wave) {
			let l = 1;
			for (const d of deps(n)) {
				const dl = len.get(d);
				if (dl !== undefined && dl + 1 > l) {
					l = dl + 1;
					prev.set(n, d);
				}
			}
			len.set(n, l);
			if (l > best) {
				best = l;
				end = n;
			}
		}
	const chain: number[] = [];
	for (let n = end; n !== undefined; n = prev.get(n)) chain.push(n);
	return chain.reverse();
}
