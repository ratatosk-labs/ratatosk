<script lang="ts">
	import { size, problemWord, type MediaFile } from '$lib/api';

	// A file at a glance: video codec · size (languages go under the title, see
	// Langs). The codec's tooltip adds bit depth, HDR and the audio format. A
	// file that is missing, cut off or unreadable says so, the reason in its tooltip.
	let { file }: { file: MediaFile } = $props();
	const m = $derived(file.media);
	const tip = $derived(
		[
			[m?.video, m?.bitDepth ? m.bitDepth + 'bit' : '', m?.hdr].filter(Boolean).join(' '),
			[m?.audio, m?.channels].filter(Boolean).join(' ')
		]
			.filter(Boolean)
			.join(' · ')
	);
</script>

<span class="font-mono text-mono-s text-fg-muted tabular-nums">
	{#if file.problem}<span class="text-danger-fg" title={file.problem}>{problemWord(file.problem)}</span><span class="text-fg-subtle"> · </span>{/if}{#if m?.video}<span title={tip}>{m.video}</span><span class="text-fg-subtle"> · </span>{/if}{size(file.size)}
</span>
