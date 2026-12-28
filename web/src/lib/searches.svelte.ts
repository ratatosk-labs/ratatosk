import { api, type Release, type Target } from './api';

/** An interactive search running (or finished) on the server. */
export type Search = {
	id: number;
	target: Target;
	label: string;
	started: string;
	running: boolean;
	phase?: 'preparing' | 'searching' | 'scoring';
	failed: boolean;
	pending: string[]; // indexers still searching
	errors?: string[];
	skipped?: string[]; // indexers left out: limited, paused or not set up
	error?: string;
	cachedAt?: string;
	onDemand?: OnDemand[]; // indexers asked only when the admin asks
	count: number; // results (season packs only, when asked for); results holds the first page
	packs: number; // season packs among them
	results?: Release[];
};

/** An onDemand indexer of a search: what asking it costs (min: the first requests find releases; max: every tier runs). */
export type OnDemand = { name: string; title: string; min: number; max: number; left: number; asked: boolean }; // left: queries left in its window, -1 no limit

/** Asks one of a search's onDemand indexers; its releases join the results. */
export async function ask(id: number, indexer: string) {
	const s = await api<Search>('POST', `/search/interactive/${id}/ask`, { indexer });
	update(s);
	loadSearches();
}

export const searches = $state<{ list: Search[]; open: number | null; grabbed: string[] }>({ list: [], open: null, grabbed: [] });

const sameTarget = (a: Target, b: Target) => a.itemId === b.itemId && a.season === b.season && a.episodeId === b.episodeId && !a.packs === !b.packs;
let timer: ReturnType<typeof setTimeout> | undefined;

/** Loads the dock (searches survive a reload) and polls while any runs. */
export async function loadSearches() {
	clearTimeout(timer);
	try {
		searches.list = await api<Search[]>('GET', '/search/interactive', undefined, { quiet: true });
	} catch {
		/* polled again below */
	}
	if (searches.list.some((s) => s.running)) timer = setTimeout(loadSearches, 2000);
}

/** Starts an interactive search (or opens the one running for the target) and shows it. */
export async function interactive(target: Target, force = false) {
	const s = await api<Search>('POST', '/search/interactive', { ...target, force });
	searches.list = [...searches.list.filter((x) => x.id !== s.id && !sameTarget(x.target, target)), s];
	searches.open = s.id;
	loadSearches();
}

/** Updates one search in the dock from a full answer. */
export function update(s: Search) {
	searches.list = searches.list.map((x) => (x.id === s.id ? { ...s, results: undefined } : x));
}

/** Stops a search and forgets it. */
export async function dismiss(id: number) {
	searches.list = searches.list.filter((s) => s.id !== id);
	if (searches.open === id) searches.open = null;
	await api('DELETE', `/search/interactive/${id}`, undefined, { quiet: true }).catch(() => {});
}

export const light = (s: Pick<Search, 'running' | 'failed'>) => (s.running ? 'bg-warning-solid animate-pulse' : s.failed ? 'bg-danger-solid' : 'bg-success-solid');

/** What a running search is doing now. */
export const progress = (s: Search | null) =>
	!s || s.phase === 'preparing' ? 'Preparing…' : s.phase === 'searching' ? `Searching ${s.pending.join(', ') || 'indexers'}…` : 'Scoring releases…';
