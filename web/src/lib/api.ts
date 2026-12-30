import { goto } from '$app/navigation';
import { toast } from 'svelte-sonner';

export type Role = 'admin' | 'viewer';
export type User = { sub: string; name: string; role: Role; version: string; libraries: Kind[]; tvdb: boolean; downloads: boolean }; // libraries: those that are on; tvdb: series may use TheTVDB; downloads: indexers and clients are set

/** A TMDB series' episode order check. missing: aired episodes of TMDB's own order (its numbering) that the
 * followed group (group: its name) lacks, never searched or grabbed; suggest: the order XEM confirms as TheTVDB's (group '': TMDB's own). */
export type OrderCheck = {
	group?: string;
	missing?: { season: number; number: number; title?: string; airDate?: string }[];
	suggest?: { group: string; name: string; dismissed?: boolean };
};

export type Item = {
	id: number;
	kind: 'series' | 'movie';
	seriesType?: 'standard' | 'daily' | 'anime';
	title: string;
	sortTitle: string;
	year?: number;
	status: string;
	monitored: boolean;
	profile: string;
	path: string;
	tvdbId?: number;
	tmdbId?: number;
	imdbId?: string;
	provider?: Provider; // series: where its metadata comes from
	episodeGroup?: string; // series on TMDB: the episode order followed ('': TMDB's own)
	tvdbNumbering?: boolean; // series on TMDB: XEM confirms TheTVDB's episode numbers, so scene numbering and names apply
	orderCheck?: OrderCheck; // series on TMDB: aired episodes its episode group lacks, an order XEM confirms as TheTVDB's
	addedAt: string;
	meta: { overview?: string; poster?: string; network?: string; runtime?: number };
	episodes: number;
	episodesWithFile: number;
	size: number;
	hasFile: boolean;
	fileCount: number;
	outside?: boolean; // its folder is outside the library roots: left alone until it is in one again
};

export type Episode = {
	id: number;
	season: number;
	number: number;
	absolute?: number;
	title: string;
	airDate?: string;
	airDateUtc?: string;
	monitored: boolean;
	fileId?: number;
	scene?: string;
};

export type MediaFile = {
	id: number;
	path: string;
	size: number;
	quality: string;
	version: number;
	group?: string;
	releaseTitle?: string;
	importedAt: string;
	episodeIds?: number[];
	tracks?: { audio?: string[]; subs?: string[] }; // absent until the file is read
	audioAssumed?: boolean; // anime: untagged audio shown as the original language
	media?: { video?: string; bitDepth?: string; hdr?: string; audio?: string; channels?: string }; // as the MediaInfo name tokens
	subFiles?: string[]; // languages of subtitle files next to it
	problem?: string; // missing on disk, cut off or unreadable
};

/** A file problem in a word: missing, cut off or unreadable. */
export const problemWord = (p: string) =>
	p.startsWith('missing') ? 'missing' : p.startsWith('file is cut off') ? 'cut off' : 'unreadable';

/** Subtitle languages of a file: its tracks, then files next to it. */
export const subLangs = (f: MediaFile) => [...new Set([...(f.tracks?.subs ?? []), ...(f.subFiles ?? [])])];

export type ItemDetail = Item & {
	seasons?: { number: number; monitored: boolean; episodes: Episode[] }[];
	files: MediaFile[];
	releaseDates?: Record<string, string>;
};

export type Rejection = { reason: string; message: string; temporary?: boolean };

export type Release = {
	key: string;
	release: { title: string; indexer: string; size: number; publishDate: string; infoUrl?: string; guid: string };
	quality?: string;
	group?: string;
	languages?: string[];
	formats?: string[];
	formatScores?: number[];
	score: number;
	rejections?: Rejection[];
	itemId?: number;
	rank: number; // position in ratatosk's order (0 is best)
	episodes?: string[];
	pack?: boolean; // a season pack
	indexers?: string[]; // every indexer with this release, when several
	grabbed?: string; // when it was last grabbed for the item (such releases come first)
};

export type Target = { itemId: number; season?: number; episodeId?: number; episodeIds?: number[]; packs?: boolean };

export class ApiError extends Error {
	constructor(
		public status: number,
		message: string
	) {
		super(message);
	}
}

/** Calls the native API. Errors are toasted unless quiet; 401 goes to the login page. */
export async function api<T = unknown>(
	method: string,
	path: string,
	body?: unknown,
	opts: { quiet?: boolean; raw?: Blob } = {}
): Promise<T> {
	const headers: Record<string, string> = { 'X-Requested-With': 'ratatosk' };
	let payload: BodyInit | undefined;
	if (opts.raw) payload = opts.raw;
	else if (body !== undefined) {
		headers['Content-Type'] = 'application/json';
		payload = JSON.stringify(body);
	}
	const res = await fetch('/api' + path, { method, headers, body: payload });
	if (res.status === 401) {
		goto('/login?next=' + encodeURIComponent(location.pathname + location.search));
		throw new ApiError(401, 'not signed in');
	}
	if (!res.ok) {
		const msg = (await res.json().catch(() => null))?.error || res.statusText || `HTTP ${res.status}`;
		if (!opts.quiet) toast.error(msg);
		throw new ApiError(res.status, msg);
	}
	return res.status === 204 ? (undefined as T) : res.json();
}

/** Runs an action, showing a loading toast while it runs (when pending is
 * given) and a success toast after; returns false when it failed. */
export async function act(fn: () => Promise<unknown>, done?: string, pending?: string): Promise<boolean> {
	const id = pending ? toast.loading(pending) : undefined;
	try {
		await fn();
		if (done) toast.success(done, { id });
		else if (id !== undefined) toast.dismiss(id);
		return true;
	} catch {
		if (id !== undefined) toast.dismiss(id);
		return false;
	}
}

/** As act, with an Undo button on the success toast that runs undo. */
export async function undoable(fn: () => Promise<unknown>, done: string, undo: () => Promise<unknown>): Promise<boolean> {
	if (!(await act(fn))) return false;
	toast.success(done, { duration: 8000, action: { label: 'Undo', onClick: () => void act(undo, 'Undone') } });
	return true;
}

export type Kind = 'series' | 'anime' | 'movie';

/** The library an item belongs to: anime is a series of type anime. */
export const kindOf = (i: { kind: string; seriesType?: string }): Kind =>
	i.kind === 'movie' ? 'movie' : i.seriesType === 'anime' ? 'anime' : 'series';

export const libraries: { kind: Kind; href: string; label: string; one: string }[] = [
	{ kind: 'series', href: '/series', label: 'Series', one: 'series' },
	{ kind: 'anime', href: '/anime', label: 'Anime', one: 'anime' },
	{ kind: 'movie', href: '/movies', label: 'Movies', one: 'movie' }
];

export function size(n: number): string {
	if (!n) return '—';
	const units = ['B', 'KB', 'MB', 'GB', 'TB'];
	let i = 0;
	while (n >= 1024 && i < units.length - 1) {
		n /= 1024;
		i++;
	}
	return `${n.toFixed(i > 2 ? 1 : 0)} ${units[i]}`;
}

export function ago(iso?: string): string {
	if (!iso) return '—';
	const s = (Date.now() - new Date(iso).getTime()) / 1000;
	if (s < 0) return date(iso);
	if (s < 90) return 'just now';
	if (s < 5400) return `${Math.round(s / 60)} min ago`;
	if (s < 129600) return `${Math.round(s / 3600)} h ago`;
	return `${Math.round(s / 86400)} d ago`;
}

export function date(iso?: string): string {
	return iso ? new Date(iso).toLocaleDateString() : '—';
}

export const ep = (e: { season: number; number: number }) =>
	`${e.season}x${String(e.number).padStart(2, '0')}`;

/** Dialog onOpenAutoFocus: focus the first text box instead of the first button or tab. */
export function focusInput(e: Event) {
	const input = (e.currentTarget as HTMLElement | null)?.querySelector<HTMLInputElement>('input:not([type=hidden])');
	if (input) {
		e.preventDefault();
		input.focus();
	}
}

export const basename = (p: string) => p.split('/').pop() ?? p;

/** A disk scan's result; Skipped says why items were not scanned (their root folder is missing or empty). */
export type ScanResult = { Added: number; Removed: number; Unmatched?: string[]; Skipped?: string };

/** Warns when a rescan did not run, so a missing share is not mistaken for an empty library. */
export const warnSkipped = (r: ScanResult) => r.Skipped && toast.warning('Not scanned', { description: r.Skipped, duration: 10000 });

/** Where a series' metadata comes from. */
export type Provider = 'tmdb' | 'tvdb';

/** One of a TMDB series' alternative episode orders. */
export type EpisodeGroup = { id: string; name: string; type: string; episodes: number; seasons: number };

/** A series' (or search result's) id at its provider, as "tmdb 1399". */
export const providerId = (r: { kind: string; provider?: string; tvdbId?: number; tmdbId?: number }) =>
	r.kind === 'movie' || r.provider === 'tmdb' ? `tmdb ${r.tmdbId}` : `tvdb ${r.tvdbId}`;
