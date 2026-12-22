<script lang="ts">
	import * as Dialog from '@pocket-id/ui/dialog';
	import { Button } from '@pocket-id/ui/button';
	import { subLangs, type Episode, type MediaFile } from '$lib/api';

	// Picks a season's episodes by their files' video codec or languages: the
	// options are the values found, most common first.
	let {
		open = $bindable(false),
		title,
		episodes,
		files,
		picked,
		onpick
	}: {
		open?: boolean;
		title: string;
		episodes: Episode[];
		files: Map<number, MediaFile>;
		picked: number[];
		onpick: (ids: number[]) => void;
	} = $props();

	const SHOWN = 6;
	let without = $state(false);
	let more = $state<Record<string, boolean>>({});
	$effect(() => {
		if (open) more = {};
	});

	const withFiles = $derived(episodes.flatMap((e) => (e.fileId && files.get(e.fileId) ? [{ e, f: files.get(e.fileId)! }] : [])));
	const rows = $derived(
		(['video', 'audio', 'subs'] as const).map((kind) => {
			const of = (f: MediaFile) =>
				kind === 'video' ? (f.media?.video ? [f.media.video] : []) : kind === 'audio' ? (f.tracks?.audio ?? []) : subLangs(f);
			const counts = new Map<string, number>();
			for (const { f } of withFiles) for (const c of of(f)) counts.set(c, (counts.get(c) ?? 0) + 1);
			const langs = [...counts].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]));
			return { kind, label: { video: 'Codec', audio: 'Audio', subs: 'Subtitles' }[kind], of, langs };
		})
	);
	const unread = $derived(withFiles.filter(({ f }) => !f.tracks).length);

	function pick(of: (f: MediaFile) => string[], code: string) {
		onpick(withFiles.filter(({ f }) => of(f).includes(code) !== without).map(({ e }) => e.id));
	}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-w-lg">
		<Dialog.Header>
			<Dialog.Title>{title}</Dialog.Title>
			<Dialog.Description>
				Picks the episodes with files {without ? 'without' : 'with'} a codec or language; picks add up.
				{#if unread}{unread} file{unread === 1 ? ' is' : 's are'} not read yet.{/if}
			</Dialog.Description>
		</Dialog.Header>
		<div class="flex gap-1">
			<Button size="sm" variant={without ? 'ghost' : 'secondary'} onclick={() => (without = false)}>With</Button>
			<Button size="sm" variant={without ? 'secondary' : 'ghost'} onclick={() => (without = true)}>Without</Button>
		</div>
		<div class="grid gap-3">
			{#each rows as r (r.kind)}
				<div class="grid grid-cols-[5.5rem_1fr] items-start gap-2">
					<span class="pt-1.5 text-control text-fg-muted">{r.label}</span>
					<div class="flex flex-wrap gap-1.5">
						{#each more[r.kind] ? r.langs : r.langs.slice(0, SHOWN) as [code, n] (code)}
							<Button size="sm" variant="outline" class="font-mono" onclick={() => pick(r.of, code)}
								title="{without ? 'Without' : 'With'} {r.kind === 'video' ? code : code.toUpperCase()}: {without ? withFiles.length - n : n} episode{(without ? withFiles.length - n : n) === 1 ? '' : 's'}">
								{r.kind === 'video' ? code : code.toUpperCase()} <span class="text-fg-muted">{n}/{withFiles.length}</span>
							</Button>
						{:else}
							<span class="pt-1.5 text-control text-fg-muted">none found</span>
						{/each}
						{#if !more[r.kind] && r.langs.length > SHOWN}
							<Button size="sm" variant="ghost" onclick={() => (more[r.kind] = true)}>+{r.langs.length - SHOWN} more</Button>
						{/if}
					</div>
				</div>
			{/each}
		</div>
		<Dialog.Footer class="items-center">
			<span class="mr-auto text-control text-fg-muted">{picked.length} episode{picked.length === 1 ? '' : 's'} selected</span>
			<Button onclick={() => (open = false)}>Done</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
