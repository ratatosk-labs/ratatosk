<script lang="ts">
	import { subLangs, type MediaFile } from '$lib/api';
	import IconAudio from '~icons/solar/volume-loud-linear';
	import IconSubs from '~icons/solar/subtitles-linear';

	// A file's audio and subtitle languages as two-letter codes; more than two
	// collapse to the count, the tooltip lists them all. An untagged track ("?")
	// reads "untagged"; on anime the API shows untagged audio as the original
	// language, marked assumed.
	let { file }: { file: MediaFile } = $props();
	const name = (c: string) => (c === '?' ? 'untagged' : c.toUpperCase());
	const groups = $derived([
		{
			icon: IconAudio,
			label: 'Audio',
			codes: file.tracks?.audio ?? [],
			note: file.audioAssumed ? ' (untagged in the file: assumed to be the original language)' : '',
			assumed: !!file.audioAssumed
		},
		{
			icon: IconSubs,
			label: 'Subtitles',
			codes: subLangs(file),
			note: file.subFiles?.length ? ` (files: ${file.subFiles.join(', ').toUpperCase()})` : '',
			assumed: false
		}
	]);
</script>

<span class="inline-flex items-center gap-3 font-mono text-mono-s text-fg-muted">
	{#each groups as g (g.label)}
		{#if g.codes.length}
			{@const Icon = g.icon}
			<span class="inline-flex items-center gap-1" title="{g.label}: {g.codes.map(name).join(', ')}{g.note}">
				<Icon class="size-3.5 shrink-0" aria-label={g.label} />
				<span class={g.assumed ? 'underline decoration-dotted underline-offset-2' : ''}>
					{#if g.codes.length > 2}{g.codes.length}{:else}{g.codes.map(name).join(' ')}{/if}
				</span>
			</span>
		{/if}
	{/each}
</span>
