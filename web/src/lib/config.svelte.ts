import { api } from './api';

type Config = {
	yaml: string;
	trashRef: string;
	secrets: { name: string; set: boolean }[];
	profiles: Record<string, 'series' | 'anime' | 'movie'>;
	defaults: { SeriesProfile: string; AnimeProfile: string; MovieProfile: string };
	qualities: Record<'series' | 'movie', string[]>;
};

let cached = $state<Config | null>(null);

export async function loadConfig(): Promise<Config> {
	cached ??= await api<Config>('GET', '/config');
	return cached;
}

export const qualities = (kind: string) => cached?.qualities[kind === 'movie' ? 'movie' : 'series'] ?? [];

export const profiles = (kind: string) =>
	Object.entries(cached?.profiles ?? {})
		.filter(([, k]) => k === kind)
		.map(([n]) => n)
		.sort();

/** Reloads the cached config: the Profiles page changed profiles or defaults. */
export function invalidateConfig() {
	cached = null;
	loadConfig();
}
