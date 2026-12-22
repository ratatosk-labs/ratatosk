<script lang="ts">
	import { Badge } from '@pocket-id/ui/badge';
	import { loadConfig } from '$lib/config.svelte';
	import Appearance from '$lib/components/Appearance.svelte';

	const config = loadConfig();
</script>

<h1 class="text-display-s font-semibold tracking-tight">Config</h1>
<p class="mt-1 text-fg-muted">The effective configuration. It lives in Git; ratatosk never changes it.</p>
{#await config then c}
	<div class="mt-6 grid gap-6 lg:grid-cols-[1fr_20rem]">
		<pre class="overflow-x-auto rounded-xl border border-border bg-surface p-4 font-mono text-mono-s">{c.yaml}</pre>
		<div class="space-y-6">
			<div>
				<h2 class="mb-2 text-heading font-semibold">TRaSH ref</h2>
				<code class="font-mono text-mono-s break-all">{c.trashRef}</code>
			</div>
			<div>
				<h2 class="mb-2 text-heading font-semibold">Secrets</h2>
				<ul class="space-y-1.5">
					{#each c.secrets as s (s.name)}
						<li><Badge variant={s.set ? 'success' : 'muted'}><span class="font-mono text-mono-s">{s.name}</span></Badge></li>
					{/each}
				</ul>
			</div>
			<Appearance />
		</div>
	</div>
{/await}
