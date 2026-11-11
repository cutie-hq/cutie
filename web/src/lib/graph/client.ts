import type { Layout, Opts, Row } from './layout';
import type { LayoutRequest } from './layout.worker';
import LayoutWorker from './layout.worker?worker';

/**
 * The layout worker, latest request wins: a reply to a request that has since
 * been replaced is dropped, so a burst of changes lays out once at the end.
 */
export class LayoutClient {
	#worker: Worker;
	#id = 0;

	constructor(onLayout: (l: Layout, ms: number) => void) {
		this.#worker = new LayoutWorker();
		this.#worker.onmessage = (e: MessageEvent<{ id: number; layout: Layout; ms: number }>) => {
			if (e.data.id === this.#id) onLayout(e.data.layout, e.data.ms);
		};
	}

	request(rows: Row[], opts: Opts) {
		const msg: LayoutRequest = { id: ++this.#id, rows, opts };
		this.#worker.postMessage(msg);
	}

	destroy() {
		this.#worker.terminate();
	}
}
