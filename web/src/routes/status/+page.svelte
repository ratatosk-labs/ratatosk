<script lang="ts">
	import * as Table from '@pocket-id/ui/table';
	import { Badge } from '@pocket-id/ui/badge';
	import * as Dialog from '@pocket-id/ui/dialog';
	import { Button } from '@pocket-id/ui/button';
	import { Input } from '@pocket-id/ui/input';
	import { api, act, ago, size, problemWord, ep, type OrderCheck } from '$lib/api';
	import { isAdmin } from '$lib/session.svelte';
	import { toast } from 'svelte-sonner';
	import { pollActivity } from '$lib/ui.svelte';
	import IconKey from '~icons/solar/key-minimalistic-linear';
	import IconLock from '~icons/solar/lock-keyhole-linear';
	import Confirm from '$lib/components/Confirm.svelte';

	type Status = {
		version: string;
		jobs: { name: string; running: boolean; lastRun: string; lastSuccess: string; lastError?: string }[];
		connections: Conn[];
		disks: { paths: string[]; free: number; total: number; low?: boolean; error?: string }[];
		apiKey: 'env' | 'ui' | ''; // the Silo plugin's key
	};
	// the API key: shown once, when made; recreating ends the old one
	let newKey = $state<string | null>(null);
	let confirmKey = $state<'recreate' | 'remove' | null>(null);
	async function makeKey() {
		let res: { key: string } | null = null;
		if (!(await act(async () => (res = await api<{ key: string }>('POST', '/apikey'))))) return;
		newKey = res!.key;
		if (status) status.apiKey = 'ui';
	}
	async function removeKey() {
		if (!(await act(() => api('DELETE', '/apikey'), 'API key removed'))) return;
		if (status) status.apiKey = '';
	}
	async function copyKey() {
		if (!newKey) return;
		await navigator.clipboard.writeText(newKey);
		toast.success('Copied');
	}
	// a secret from its variable is read-only here; without one it can be set (never shown back)
	type Secret = { name: string; label: string; source: 'env' | 'ui' | '' };
	type Conn = { name: string; ok: boolean; missing?: boolean; off?: boolean; degraded?: boolean; error?: string; secrets: Secret[] }; // off: optional, no key (TheTVDB); degraded: answers, but a service behind it fails
	// limited (at a limit until the window frees a query), paused (backing off after failures)
	type IxState = 'ok' | 'limited' | 'paused' | 'bad config' | 'not set up';
	type Indexer = {
		name: string;
		title: string;
		url: string;
		state: IxState;
		until?: string;
		error?: string;
		lastSuccess?: string;
		queries: number;
		grabs: number;
		limits: { queries?: number; grabs?: number; window: string };
		lastRss?: { at: string; releases: number; ms: number };
		secret?: Secret;
	};
	let status = $state<Status | null>(null);
	let indexers = $state<Indexer[]>([]);
	// the secrets dialog edits a connection's secrets, or an indexer's key
	type Editing = { name: string; secrets: Secret[]; indexer?: string };
	let editing = $state<Editing | null>(null);
	let values = $state<Record<string, string>>({});
	const editable = (c: Editing) => (c.secrets ?? []).some((s) => s.source !== 'env');
	const ixEdit = (ix: Indexer): Editing => ({ name: ix.title, secrets: ix.secret ? [ix.secret] : [], indexer: ix.name });
	const ixWorks = (ix: Indexer) => ix.state === 'ok' || ix.state === 'limited';
	function edit(c: Editing) {
		values = {};
		editing = c;
	}
	// saves each secret typed in, then shows the connection or indexer as checked again
	async function save(remove?: Secret) {
		if (!editing) return;
		const { name, indexer } = editing;
		const todo = remove ? [[remove.name, '']] : Object.entries(values).filter(([, v]) => v.trim());
		if (!todo.length) return;
		let conns: Conn[] | null = null;
		const ok = await act(async () => {
			for (const [n, v] of todo) conns = await api<Conn[]>(v ? 'PUT' : 'DELETE', `/secrets/${n}`, v ? { value: v } : undefined);
		});
		if (!ok || !conns || !status) return;
		status.connections = conns;
		pollActivity();
		values = {};
		let works: boolean, why: string | undefined;
		if (indexer) {
			indexers = await api<Indexer[]>('GET', '/indexers');
			const ix = indexers.find((x) => x.name === indexer)!;
			[works, why] = [ixWorks(ix), ix.error ?? ix.state];
			editing = remove || !works ? ixEdit(ix) : null;
		} else {
			const c = (conns as Conn[]).find((x) => x.name === name)!;
			[works, why] = [c.ok, c.error];
			editing = remove || !works ? c : null; // open again to retry when it still does not answer
		}
		if (remove) toast.success(`${remove.label} of ${name} removed`);
		else if (works) toast.success(`${name} answers`);
		else toast.error(`${name}: ${why}`);
	}
	async function retry(ix: Indexer) {
		let rows: Indexer[] | null = null;
		if (!(await act(async () => (rows = await api<Indexer[]>('POST', `/indexers/${ix.name}/retry`))))) return;
		indexers = rows!;
		const now = indexers.find((x) => x.name === ix.name)!;
		if (ixWorks(now)) toast.success(`${ix.title} answers`);
		else toast.error(`${ix.title}: ${now.error ?? now.state}`);
		pollActivity();
	}
	const ixVariant = (s: IxState) => (s === 'ok' ? 'success' : s === 'bad config' ? 'destructive' : s === 'limited' ? 'muted' : 'warning');
	const used = (n: number, limit?: number) => (limit ? `${n} / ${limit}` : String(n));
	const until = (t?: string) => (t ? new Date(t).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' }) : '');
	type Problem = { id: number; itemId: number; title: string; kind: string; path: string; size: number; problem: string };
	let problems = $state<Problem[]>([]);
	// series whose TMDB episode group lacks aired episodes, or that XEM suggests another order for
	type OrderIssue = OrderCheck & { itemId: number; title: string };
	let orders = $state<OrderIssue[]>([]);

	$effect(() => {
		api<Status>('GET', '/status').then((s) => (status = s));
		api<Indexer[]>('GET', '/indexers').then((i) => (indexers = i));
		api<Problem[]>('GET', '/files/problems').then((p) => (problems = p));
		api<OrderIssue[]>('GET', '/series/order-checks').then((o) => (orders = o));
	});
	const never = (t?: string) => !t || t.startsWith('0001');

</script>

<h1 class="text-display-s font-semibold tracking-tight">Status</h1>
{#if status}
	<p class="mt-1 text-fg-muted">ratatosk {status.version}</p>

	<h2 class="mt-8 mb-2 text-heading font-semibold">Connections</h2>
	<div class="flex flex-wrap gap-3">
		{#each status.connections as c (c.name)}
			<div class="rounded-lg border border-border bg-surface px-4 py-3" title={c.error}>
				<div class="flex items-center gap-2">
					<Badge variant={c.ok ? 'success' : c.off ? 'muted' : c.missing || c.degraded ? 'warning' : 'destructive'}>{c.name}</Badge>
					{#if isAdmin() && c.secrets?.length}
						<Button size="icon-sm" variant="ghost" class="-my-1 ml-auto {c.missing ? 'text-warning-fg' : 'text-fg-muted'}" onclick={() => edit(c)}
							aria-label="Secrets of {c.name}" title={editable(c) ? 'Set its secret' : 'Its secret comes from the environment'}><IconKey /></Button>
					{/if}
				</div>
				{#if c.error}<div class="mt-1 max-w-xs text-caption {c.off ? 'text-fg-muted' : c.missing || c.degraded ? 'text-warning-fg' : 'text-danger-fg'}">{c.error}</div>{/if}
			</div>
		{/each}
	</div>

	{#if isAdmin()}
		<h2 class="mt-8 mb-2 text-heading font-semibold">API key</h2>
		<div class="max-w-xl rounded-lg border border-border bg-surface px-4 py-3">
			<p class="text-caption text-fg-muted">For the Silo plugin: it reaches only the request API (<code>/api/requests</code>).</p>
			<div class="mt-2 flex items-center gap-2">
				{#if status.apiKey === 'env'}
					<p class="flex items-center gap-1.5 text-caption text-fg-muted"><IconLock class="size-3.5" /> From <code>RATATOSK_API_KEY</code></p>
				{:else if status.apiKey === 'ui'}
					<Badge variant="success">set</Badge>
					<Button size="sm" variant="ghost" class="ml-auto" onclick={() => (confirmKey = 'recreate')}>Recreate</Button>
					<Button size="sm" variant="ghost" onclick={() => (confirmKey = 'remove')}>Remove</Button>
				{:else}
					<Badge variant="muted">none</Badge>
					<Button size="sm" class="ml-auto" onclick={makeKey}>Create</Button>
				{/if}
			</div>
		</div>
	{/if}

	{#if indexers.length}
		<h2 class="mt-8 mb-2 text-heading font-semibold">Indexers</h2>
		<Table.Root>
			<Table.Header>
				<Table.Row>
					<Table.Head>Indexer</Table.Head><Table.Head>State</Table.Head><Table.Head class="text-right">Queries</Table.Head>
					<Table.Head class="text-right">Grabs</Table.Head><Table.Head>Last RSS</Table.Head><Table.Head></Table.Head>
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#each indexers as ix (ix.name)}
					<Table.Row>
						<Table.Cell>
							<div class="font-medium">{ix.title}</div>
							<div class="max-w-xs truncate font-mono text-mono-s text-fg-muted" title={ix.url}>{ix.url}</div>
						</Table.Cell>
						<Table.Cell class="max-w-sm">
							<Badge variant={ixVariant(ix.state)}>{ix.state}</Badge>
							{#if ix.until}<span class="ml-1 text-caption text-fg-muted">until {until(ix.until)}</span>{/if}
							{#if ix.error}<div class="mt-1 truncate text-caption {ix.state === 'bad config' ? 'text-danger-fg' : 'text-warning-fg'}" title={ix.error}>{ix.error}</div>{/if}
						</Table.Cell>
						<Table.Cell class="text-right font-mono text-mono-s tabular-nums" title="In the {ix.limits.window === '1h0m0s' ? 'last hour' : 'last 24h'}">{used(ix.queries, ix.limits.queries)}</Table.Cell>
						<Table.Cell class="text-right font-mono text-mono-s tabular-nums">{used(ix.grabs, ix.limits.grabs)}</Table.Cell>
						<Table.Cell class="text-fg-muted">{ix.lastRss ? `${ago(ix.lastRss.at)} · ${ix.lastRss.releases} releases` : '—'}</Table.Cell>
						<Table.Cell class="text-right whitespace-nowrap">
							{#if isAdmin()}
								{#if ix.state === 'paused' || ix.state === 'bad config'}<Button size="sm" variant="ghost" onclick={() => retry(ix)}>Retry now</Button>{/if}
								{#if ix.secret}
									<Button size="icon-sm" variant="ghost" class={ix.state === 'not set up' ? 'text-warning-fg' : 'text-fg-muted'} onclick={() => edit(ixEdit(ix))}
										aria-label="API key of {ix.title}" title={ix.secret.source === 'env' ? 'Its key comes from the environment' : 'Set its API key'}><IconKey /></Button>
								{/if}
							{/if}
						</Table.Cell>
					</Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
	{/if}

	{#if status.disks.length}
		<h2 class="mt-8 mb-2 text-heading font-semibold">Disks</h2>
		<div class="flex flex-wrap gap-3">
			{#each status.disks as d (d.paths[0])}
				{@const used = d.total ? Math.round((100 * (d.total - d.free)) / d.total) : 0}
				<div class="w-72 rounded-lg border border-border bg-surface px-4 py-3">
					{#each d.paths as p (p)}<div class="truncate font-mono text-mono-s" title={p}>{p}</div>{/each}
					{#if d.error}
						<div class="mt-1 text-caption text-danger-fg">{d.error}</div>
					{:else}
						<div class="mt-2 h-1.5 rounded-xs bg-fill-muted"><div class="h-full rounded-xs {d.low ? 'bg-warning-solid' : 'bg-primary'}" style="width: {used}%"></div></div>
						<div class="mt-1 text-caption {d.low ? 'text-warning-fg' : 'text-fg-muted'}">{size(d.free)} free of {size(d.total)}{d.low ? ' · running low' : ''}</div>
					{/if}
				</div>
			{/each}
		</div>
	{/if}

	<h2 class="mt-8 mb-2 text-heading font-semibold">Jobs</h2>
	<Table.Root>
		<Table.Header>
			<Table.Row><Table.Head>Job</Table.Head><Table.Head>Last run</Table.Head><Table.Head>Last success</Table.Head><Table.Head>Error</Table.Head></Table.Row>
		</Table.Header>
		<Table.Body>
			{#each status.jobs as j (j.name)}
				<Table.Row>
					<Table.Cell class="font-medium">{j.name} {#if j.running}<Badge variant="warning">running</Badge>{/if}</Table.Cell>
					<Table.Cell class="text-fg-muted">{never(j.lastRun) ? 'not yet' : ago(j.lastRun)}</Table.Cell>
					<Table.Cell class="text-fg-muted">{never(j.lastSuccess) ? '—' : ago(j.lastSuccess)}</Table.Cell>
					<Table.Cell class="max-w-md truncate text-caption text-danger-fg" title={j.lastError}>{j.lastError ?? ''}</Table.Cell>
				</Table.Row>
			{/each}
		</Table.Body>
	</Table.Root>
{/if}

{#if problems.length}
	<!-- found by the hourly tracks job and folder pass; act on them on the item page -->
	<h2 class="mt-8 mb-2 text-heading font-semibold">Files with problems</h2>
	<Table.Root>
		<Table.Header>
			<Table.Row><Table.Head>Item</Table.Head><Table.Head>File</Table.Head><Table.Head>Problem</Table.Head><Table.Head class="text-right">Size</Table.Head></Table.Row>
		</Table.Header>
		<Table.Body>
			{#each problems as p (p.id)}
				<Table.Row>
					<Table.Cell class="font-medium"><a href="/item/{p.itemId}" class="hover:underline">{p.title}</a></Table.Cell>
					<Table.Cell class="max-w-md"><div class="truncate font-mono text-mono-s" title={p.path}>{p.path}</div></Table.Cell>
					<Table.Cell class="text-caption text-danger-fg" title={p.problem}>{problemWord(p.problem)}</Table.Cell>
					<Table.Cell class="text-right font-mono text-mono-s text-fg-muted tabular-nums">{size(p.size)}</Table.Cell>
				</Table.Row>
			{/each}
		</Table.Body>
	</Table.Root>
{/if}

{#if orders.length}
	<!-- from the order check after each refresh and daily; act on them on the series page -->
	<h2 class="mt-8 mb-2 text-heading font-semibold">Episode orders</h2>
	<Table.Root>
		<Table.Header>
			<Table.Row><Table.Head>Series</Table.Head><Table.Head>Finding</Table.Head></Table.Row>
		</Table.Header>
		<Table.Body>
			{#each orders as o (o.itemId)}
				<Table.Row>
					<Table.Cell class="font-medium"><a href="/item/{o.itemId}" class="hover:underline">{o.title}</a></Table.Cell>
					<Table.Cell class="text-caption">
						{#if o.missing?.length}
							<div class="text-warning-fg">
								“{o.group}” lacks {o.missing.length} aired episode{o.missing.length === 1 ? '' : 's'} TMDB has (latest {ep(o.missing[o.missing.length - 1])}):
								not searched or grabbed
							</div>
						{/if}
						{#if o.suggest}<div class="text-fg-muted">XEM confirms “{o.suggest.name}” as TheTVDB's numbering</div>{/if}
					</Table.Cell>
				</Table.Row>
			{/each}
		</Table.Body>
	</Table.Root>
{/if}

<Dialog.Root open={editing !== null} onOpenChange={(o) => !o && (editing = null)}>
	<Dialog.Content class="max-w-md">
		{#if editing}
			<Dialog.Header>
				<Dialog.Title>{editing.name}</Dialog.Title>
				<Dialog.Description>
					{editable(editing)
						? 'Stored encrypted in ratatosk and never shown again. An environment variable, when set, takes over.'
						: 'Set by environment variables: change them where ratatosk is deployed.'}
				</Dialog.Description>
			</Dialog.Header>
			<form id="secrets" class="flex flex-col gap-3" onsubmit={(e) => (e.preventDefault(), save())}>
				{#each editing.secrets as s (s.name)}
					<div class="grid gap-1.5">
						<label for={s.name} class="text-control font-medium">{s.label}</label>
						{#if s.source === 'env'}
							<p class="flex items-center gap-1.5 text-caption text-fg-muted"><IconLock class="size-3.5" /> From <code>{s.name}</code></p>
						{:else}
							<div class="flex gap-2">
								<Input id={s.name} type={s.label === 'Username' ? 'text' : 'password'} autocomplete="off" bind:value={values[s.name]}
									placeholder={s.source === 'ui' ? 'Set: type to replace' : 'Not set'} />
								{#if s.source === 'ui'}<Button variant="ghost" onclick={() => save(s)}>Remove</Button>{/if}
							</div>
						{/if}
					</div>
				{/each}
			</form>
			<Dialog.Footer>
				<Button variant="ghost" onclick={() => (editing = null)}>{editable(editing) ? 'Cancel' : 'Close'}</Button>
				{#if editable(editing)}<Button type="submit" form="secrets" disabled={!Object.values(values).some((v) => v?.trim())}>Save</Button>{/if}
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<Confirm open={confirmKey !== null} title={confirmKey === 'remove' ? 'Remove the API key?' : 'Recreate the API key?'}
	action={confirmKey === 'remove' ? 'Remove' : 'Recreate'} destructive
	onconfirm={() => (confirmKey === 'remove' ? removeKey() : makeKey(), (confirmKey = null))}>
	The old key stops working at once: Silo cannot reach ratatosk until it has {confirmKey === 'remove' ? 'a new one' : 'the new one'}.
</Confirm>

<Dialog.Root open={newKey !== null} onOpenChange={(o) => !o && (newKey = null)}>
	<Dialog.Content class="max-w-md">
		<Dialog.Header>
			<Dialog.Title>API key</Dialog.Title>
			<Dialog.Description>Copy it into the ratatosk server in Silo now: it is not shown again.</Dialog.Description>
		</Dialog.Header>
		<Input readonly value={newKey ?? ''} class="font-mono" onfocus={(e) => e.currentTarget.select()} />
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (newKey = null)}>Close</Button>
			<Button onclick={copyKey}>Copy</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
