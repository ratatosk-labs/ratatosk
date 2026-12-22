<script lang="ts">
	import { searches, dismiss, light } from '$lib/searches.svelte';
	import IconClose from '~icons/solar/close-circle-linear';
</script>

<!-- minimized interactive searches: click to expand, × to stop and forget -->
{#if searches.list.length}
	<div class="fixed bottom-4 left-4 z-40 flex max-w-[min(22rem,calc(100vw-2rem))] flex-col gap-1.5 lg:left-[16.5rem]">
		{#each searches.list.filter((s) => s.id !== searches.open) as s (s.id)}
			<div class="flex items-center gap-2 rounded-md border border-border bg-surface-raised/90 py-1 ps-3 pe-1 text-control shadow-overlay backdrop-blur">
				<span class="size-2 shrink-0 rounded-full {light(s)}" title={s.running ? 'Searching' : s.failed ? 'Failed' : 'Done'}></span>
				<button class="min-w-0 flex-1 truncate py-1 text-left hover:underline" onclick={() => (searches.open = s.id)}
					title="Show results">{s.label}</button>
				<span class="shrink-0 text-caption text-fg-muted tabular-nums">{s.running ? '…' : s.failed ? 'failed' : s.count}</span>
				<button class="shrink-0 rounded-xs p-1 text-fg-muted hover:bg-fill-hover hover:text-fg" aria-label="Stop and close {s.label}"
					onclick={() => dismiss(s.id)}><IconClose class="size-4" /></button>
			</div>
		{/each}
	</div>
{/if}
