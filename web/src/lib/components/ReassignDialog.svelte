<script lang="ts">
	import * as Dialog from '@pocket-id/ui/dialog';
	import * as Select from '@pocket-id/ui/select';
	import { Button } from '@pocket-id/ui/button';
	import { Checkbox } from '@pocket-id/ui/checkbox';
	import { Label } from '@pocket-id/ui/label';
	import { Input } from '@pocket-id/ui/input';
	import { api, act, ep, type Episode, type Item, type ItemDetail, type MediaFile } from '$lib/api';

	let { file = $bindable(null), item, ondone }: { file: MediaFile | null; item: ItemDetail; ondone: () => void } = $props();

	let items = $state<Item[]>([]);
	let target = $state('');
	let detail = $state<ItemDetail | null>(null);
	let episodes = $state<number[]>([]);
	let query = $state('');

	// "s5", "s05e03", "5x03", "5.3", "e12" filter by number; anything else fuzzy-matches the title
	// (each word's letters in order). Checked episodes always stay listed.
	const norm = (t: string) => t.toLowerCase().normalize('NFKD').replace(/[^a-z0-9 ]/g, '');
	const fuzzy = (word: string, text: string) => {
		let i = 0;
		for (const ch of text) if (ch === word[i]) i++;
		return i === word.length;
	};
	function matches(e: Episode, q: string): boolean {
		const num = q.trim().match(/^(?:s?(\d+)\s*(?:[ex.]\s*(\d+))?|e(\d+))$/i);
		if (num) {
			const [, season, epi, onlyEp] = num;
			if (onlyEp) return e.number === Number(onlyEp);
			return e.season === Number(season) && (epi === undefined || e.number === Number(epi));
		}
		const title = norm(e.title ?? '');
		return norm(q).split(/\s+/).filter(Boolean).every((w) => title.includes(w) || fuzzy(w, title));
	}
	const shown = $derived(
		(detail?.seasons ?? []).flatMap((s) => s.episodes).filter((e) => !query.trim() || episodes.includes(e.id) || matches(e, query))
	);

	$effect(() => {
		if (!file) return;
		target = String(item.id);
		episodes = file.episodeIds ?? [];
		query = '';
		api<Item[]>('GET', '/items').then((v) => (items = v.filter((i) => i.kind === item.kind)));
	});
	$effect(() => {
		if (target) api<ItemDetail>('GET', '/items/' + target).then((d) => (detail = d));
	});

	async function save() {
		const body = { itemId: Number(target), episodeIds: item.kind === 'series' ? episodes : undefined };
		if (await act(() => api('PUT', `/files/${file!.id}`, body), 'File reassigned')) {
			file = null;
			ondone();
		}
	}
</script>

<Dialog.Root open={file !== null} onOpenChange={(o) => !o && (file = null)}>
	<Dialog.Content class="max-w-lg">
		<Dialog.Header>
			<Dialog.Title>Reassign file</Dialog.Title>
			<Dialog.Description class="break-all">{file?.path}</Dialog.Description>
		</Dialog.Header>
		<div class="grid gap-1.5">
			<Label>{item.kind === 'movie' ? 'Movie' : 'Series'}</Label>
			<Select.Root type="single" bind:value={target} disabled={items.length < 2} onValueChange={() => (episodes = [])}>
				<Select.Trigger>{items.find((i) => String(i.id) === target)?.title ?? item.title}</Select.Trigger>
				<Select.Content class="max-h-72">
					{#each items as i (i.id)}<Select.Item value={String(i.id)}>{i.title} {i.year ?? ''}</Select.Item>{/each}
				</Select.Content>
			</Select.Root>
		</div>
		{#if item.kind === 'series' && detail}
			<Input bind:value={query} placeholder="Filter: title, s05e03, 5x03, e12" aria-label="Filter episodes" />
			<div class="h-72 overflow-y-auto rounded-md border border-border p-2">
				{#each shown as e (e.id)}
					<Label class="flex items-center gap-2 py-1">
						<Checkbox checked={episodes.includes(e.id)}
							onCheckedChange={(c) => (episodes = c ? [...episodes, e.id] : episodes.filter((x) => x !== e.id))} />
						<span class="tabular-nums text-fg-muted">{ep(e)}</span>{e.title}
					</Label>
				{:else}
					<p class="py-6 text-center text-caption text-fg-muted">No episode matches.</p>
				{/each}
			</div>
		{/if}
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (file = null)}>Cancel</Button>
			<Button onclick={save} disabled={item.kind === 'series' && episodes.length === 0}>Reassign</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
