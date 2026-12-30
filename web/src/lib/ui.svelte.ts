import { toast } from 'svelte-sonner';
import { api, type Kind, type Target } from './api';
import { interactive } from './searches.svelte';
import { invalidateItems } from './items.svelte';

/** App-wide dialogs, opened from anywhere (sidebar, palette, pages). */
export const ui = $state<{
	add: Kind | 'any' | null; // any: one search over series and movies, the kind guessed
	addFrom: { path: string; term: string } | null;
	addTerm: string;
	palette: boolean;
	nav: boolean;
	library: Kind | null;
}>({
	add: null,
	addFrom: null, // adding a folder already in a root: search with term, keep the folder
	addTerm: '', // a title typed elsewhere (the palette): the dialog opens searching for it
	palette: false,
	nav: false,
	library: null // the library of the item page shown
});

export type Task = { id: number; label: string; by: string; started: string; finished?: string; result?: string; error?: string; target?: Target; done?: number; total?: number };

/** Opens a search task's results: an interactive search, answered from the release cache. */
export const showResults = (t: Task) => t.target && interactive(t.target);

/** The queue's size; attention: downloads that need an admin, warnings: ones that may sort themselves out. */
export type QueueSummary = { count: number; attention: number; warnings: number };

// config and connections: admins only; connections 'missing' (a secret is not set), 'degraded' (yggdrasil answers, TMDB or TheTVDB behind it fails), 'down' (a service does not answer) or 'disk' (low on space)
// tvdbLeft: series still on TheTVDB while it is off (admins); groupsBehind: series whose episode group lacks aired episodes (admins); outside: items outside the library roots (admins); unknown: entries unknown in the roots (admins)
type Activity = { tasks: Task[]; jobs: string[]; queue: QueueSummary; config?: string; connections?: '' | 'missing' | 'degraded' | 'down' | 'disk'; tvdbLeft?: number; groupsBehind?: number; outside?: number; unknown?: number };

export const activity = $state<Activity>({
	tasks: [],
	jobs: [],
	queue: { count: 0, attention: 0, warnings: 0 }
});

const announced = new Set<number>();
let timer: ReturnType<typeof setTimeout> | undefined;

/** Polls /api/activity: every 2 s while something runs, else every 30 s.
 * Finished tasks started in this session are toasted once. */
export async function pollActivity(soon = false) {
	clearTimeout(timer);
	if (soon) await new Promise((r) => setTimeout(r, 300));
	try {
		const a = await api<Activity>('GET', '/activity', undefined, { quiet: true });
		for (const t of a.tasks) {
			if (!t.finished && !announced.has(t.id)) announced.add(-t.id);
			if (t.finished && announced.has(-t.id) && !announced.has(t.id)) {
				announced.add(t.id);
				const action = t.target ? { action: { label: 'Show results', onClick: () => showResults(t) } } : {};
				invalidateItems(); // a task may have changed items (files found, renamed)
				if (t.error) toast.error(`${t.label}: ${t.error}`, action);
				else toast.success(`${t.label}: ${t.result}`, action);
			}
		}
		activity.tasks = a.tasks;
		activity.jobs = a.jobs;
		activity.queue = a.queue;
		activity.config = a.config;
		activity.connections = a.connections;
		activity.tvdbLeft = a.tvdbLeft;
		activity.groupsBehind = a.groupsBehind;
		activity.outside = a.outside;
		activity.unknown = a.unknown;
	} catch {
		/* signed out or offline */
	}
	const busy = activity.tasks.some((t) => !t.finished) || activity.jobs.length > 0;
	timer = setTimeout(pollActivity, busy ? 2000 : 30000);
}

/** Starts a search task and watches it. */
export async function startSearch(target: Target) {
	const r = await api<{ task: Task }>('POST', '/search', target);
	toast.info(r.task.label + ' started');
	watchTask(r.task);
}

/** Watches a task started here: its result is toasted when it finishes. */
export function watchTask(t: Task) {
	announced.add(-t.id);
	pollActivity(true);
}

/** The command palette's panel (Pocket ID Command.Dialog), for dialogs that should look like it. */
export const paletteClass =
	'top-[15%] max-w-(--palette-w) translate-y-0 gap-0 overflow-hidden rounded-lg border-fg/6 bg-surface-raised/72 p-0 backdrop-blur-[40px] backdrop-saturate-150 dark:border-fg/10';
