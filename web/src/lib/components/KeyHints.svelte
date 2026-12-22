<script lang="ts">
	let { hints }: { hints: [string, string][] } = $props();
</script>

<div class="flex flex-wrap gap-x-4 gap-y-1 border-t border-fg/6 px-3 py-2 text-caption text-fg-muted">
	{#each hints as [key, what] (key)}
		<span><kbd class="mr-1 rounded-xs bg-fg/6 px-1.5 py-0.5 font-mono text-mono-s">{key}</kbd>{what}</span>
	{/each}
</div>
