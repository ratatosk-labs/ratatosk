<script lang="ts" module>
	import { size } from '$lib/api';

	/** A download in the queue, as /api/queue lists it. */
	export type QueueEntry = { id: number; client: string; clientUrl?: string; title: string; indexer?: string; state: string; error?: string;
		itemId?: number; episodeIds?: number[]; quality?: string; size: number; remaining: number; eta?: number; speed?: number;
		grabbedAt: string; grabbedBy: string };

	// The badge carries the status; the message (client status or import problem) is the progress caption,
	// so a row keeps its shape whatever happens to the download.
	export type Status = { label: string; tone: 'muted' | 'warning' | 'destructive'; note?: string };
	export function status(e: QueueEntry): Status {
		const msg = e.error ?? '';
		if (e.state === 'queued') return { label: msg ? 'paused' : 'queued', tone: 'muted' };
		if (e.state === 'downloading') {
			if (msg.startsWith('post-processing: ')) return { label: msg.slice(17), tone: 'muted' };
			return msg ? { label: 'warning', tone: 'warning', note: msg } : { label: 'downloading', tone: 'muted' };
		}
		if (e.state === 'completed' && msg.startsWith('waiting: ')) return { label: 'import waiting', tone: 'warning', note: msg.slice(9) };
		if (e.state === 'completed' && msg) return { label: 'needs import', tone: 'destructive', note: msg.replace(/^needs manual import: /, '') };
		return { label: e.state, tone: 'muted' };
	}
	// queue order: downloading (and post-processing) first, then finished ones waiting on import, then those
	// still waiting in the client (paused last); grab order within each
	const rank = (e: QueueEntry) => (e.state === 'downloading' ? 0 : e.state === 'queued' ? (e.error ? 3 : 2) : 1);
	export const byProgress = (a: QueueEntry, b: QueueEntry) => rank(a) - rank(b) || a.id - b.id;
	const pct = (e: QueueEntry) => (e.size ? Math.round((100 * (e.size - e.remaining)) / e.size) : 0);
	// time left: "45 s", "12 min", "3 h 5 min"
	const left = (s: number) => (s < 60 ? s + ' s' : s < 3600 ? Math.round(s / 60) + ' min' : Math.floor(s / 3600) + ' h ' + Math.round((s % 3600) / 60) + ' min');
	/** Done / total, time left and speed while downloading. */
	export const amounts = (e: QueueEntry) =>
		`${size(e.size - e.remaining)} / ${size(e.size)}${e.eta ? ' · ' + left(e.eta) : ''}${e.speed && e.state === 'downloading' && !e.error ? ' · ' + size(e.speed) + '/s' : ''}`;
</script>

<script lang="ts">
	// labelled: the state leads the caption (where no State column stands beside it), unless it is plain "downloading"
	let { entry, labelled = false }: { entry: QueueEntry; labelled?: boolean } = $props();
	const st = $derived(status(entry));
	const lead = $derived(labelled && st.label !== 'downloading' ? st.label + ' · ' : '');
</script>

<div class="h-1.5 rounded-xs bg-fill-muted"><div class="h-full rounded-xs {st.tone === 'destructive' ? 'bg-danger-solid' : 'bg-primary'}" style="width: {pct(entry)}%"></div></div>
{#if st.note}
	<div class="mt-1 truncate text-caption {st.tone === 'destructive' ? 'text-danger-fg' : st.tone === 'warning' && labelled ? 'text-warning-fg' : 'text-fg-muted'}" title={st.note}>{lead}{st.note}</div>
{:else}
	<div class="mt-1 truncate text-caption text-fg-muted" title={amounts(entry)}>{lead}{amounts(entry)}</div>
{/if}
