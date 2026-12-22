import { api, type Item } from './api';

const state = $state<{ all: Item[]; loaded: boolean }>({ all: [], loaded: false });
let pending: Promise<void> | null = null;
let latest = 0;

/** Loads library items once (for labels, pickers and the palette). */
export function loadItems(force = false): Promise<void> {
	if (force || (!state.loaded && !pending)) {
		const n = ++latest; // a slower earlier load never overwrites a newer one
		const p: Promise<void> = api<Item[]>('GET', '/items')
			.then((v) => {
				if (n !== latest) return;
				state.all = v;
				state.loaded = true;
			})
			.finally(() => {
				if (pending === p) pending = null; // a failed load is tried again next time
			});
		pending = p;
	}
	return pending ?? Promise.resolve();
}
export const invalidateItems = () => loadItems(true);
export const itemList = () => state.all;
export const itemsLoaded = () => state.loaded;
export const itemTitles = () => Object.fromEntries(state.all.map((i) => [i.id, i.title])) as Record<number, string>;
