// Runs the graph layout off the main thread. One request in, one layout out;
// the client drops replies to requests it has since replaced.
import { layout, type Opts, type Row } from './layout';

export interface LayoutRequest {
	id: number;
	rows: Row[];
	opts: Opts;
}

self.onmessage = (e: MessageEvent<LayoutRequest>) => {
	const { id, rows, opts } = e.data;
	const t0 = performance.now();
	const out = layout(rows, opts);
	self.postMessage({ id, layout: out, ms: performance.now() - t0 });
};
