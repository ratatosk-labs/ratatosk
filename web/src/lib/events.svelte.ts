// Live updates: the server streams each new history row (GET /api/events), and pages reload what it
// touched. A `reset` (too far behind after a reconnect) is passed on as null: reload everything.
export type Change = { id: number; action: string; itemId?: number };
type Listener = (c: Change | null) => void;

const listeners = new Set<Listener>();
let source: EventSource | null = null;

function emit(c: Change | null) {
	for (const l of listeners) l(c);
}

/** Opens the stream once signed in; the browser reconnects by itself, resuming after the last event. */
export function startEvents() {
	if (source) return;
	source = new EventSource('/api/events');
	source.addEventListener('change', (e) => emit(JSON.parse((e as MessageEvent).data)));
	source.addEventListener('reset', () => emit(null));
	source.onerror = () => {
		// closed for good (signed out: 401): start again on the next sign-in
		if (source?.readyState === EventSource.CLOSED) source = null;
	};
}

/** Calls fn for each change (null: reload everything); returns the unsubscribe, for an $effect. */
export function onChange(fn: Listener): () => void {
	listeners.add(fn);
	return () => listeners.delete(fn);
}

/** fn at once, then at most once per wait: a single change shows straight away, a burst (a library
 * import) becomes a reload every wait, the last one after the burst. */
export function throttle(fn: () => void, wait = 2000) {
	let timer: ReturnType<typeof setTimeout> | undefined;
	let again = false;
	const tick = () => {
		if (!again) {
			timer = undefined;
			return;
		}
		again = false;
		fn();
		timer = setTimeout(tick, wait);
	};
	return () => {
		if (timer) {
			again = true;
			return;
		}
		fn();
		timer = setTimeout(tick, wait);
	};
}

export const isDownload = (c: Change) => c.action === 'release.grabbed' || c.action.startsWith('download.');
