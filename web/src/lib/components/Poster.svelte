<script lang="ts">
	import IconVideo from '~icons/solar/videocamera-record-linear';
	let { src, title, class: cls = '' }: { src?: string; title: string; class?: string } = $props();

	// The metadata gives full-size posters (TMDB originals average ~1 MB); a grid
	// of them loads slowly and drops some. Both hosts serve small versions:
	// TMDB by size in the path, TheTVDB as <name>_t.<ext>. If the small one
	// fails, the original is tried before the placeholder.
	function small(u: string) {
		if (u.includes('image.tmdb.org/t/p/original/')) return u.replace('/t/p/original/', '/t/p/w342/');
		if (u.includes('artworks.thetvdb.com/banners/') && !/_t\.\w+$/.test(u)) return u.replace(/\.(\w+)$/, '_t.$1');
		return u;
	}
	let tried = $state(0); // 0: small, 1: original, 2: placeholder
	$effect.pre(() => {
		void src; // a box reused for another poster starts over
		tried = 0;
	});
	const url = $derived(src ? (tried === 0 ? small(src) : src) : '');
	const failed = $derived(!src || tried > 1 || (tried === 1 && small(src) === src));
</script>

<div class="relative aspect-[2/3] overflow-hidden rounded-md bg-fill-muted {cls}">
	{#if !failed}
		<img src={url} alt={title} loading="lazy" class="h-full w-full object-cover" onerror={() => tried++} />
	{:else}
		<div class="flex h-full items-center justify-center p-[12%] text-center text-caption text-fg-subtle">
			<div class="flex flex-col items-center gap-2"><IconVideo class="size-1/2 max-h-6 max-w-6" />{#if title}{title}{/if}</div>
		</div>
	{/if}
</div>
