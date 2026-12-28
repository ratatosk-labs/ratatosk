<script lang="ts">
	import * as Table from '@pocket-id/ui/table';
	import * as Dialog from '@pocket-id/ui/dialog';
	import { Badge } from '@pocket-id/ui/badge';
	import { Button } from '@pocket-id/ui/button';
	import { Input } from '@pocket-id/ui/input';
	import { Label } from '@pocket-id/ui/label';
	import { Checkbox } from '@pocket-id/ui/checkbox';
	import { toast } from 'svelte-sonner';
	import { api, act, ago } from '$lib/api';
	import Confirm from '$lib/components/Confirm.svelte';
	import IconLock from '~icons/solar/lock-keyhole-linear';
	import IconEdit from '~icons/solar/pen-linear';
	import IconTrash from '~icons/solar/trash-bin-minimalistic-2-linear';

	// API keys are declared in the config (apiKeys); their secrets come from
	// their variable, else they are made here, shown once.
	type Key = { name: string; scope: 'read' | 'requests'; env: string; source: 'env' | 'ui' | ''; lastUsed?: string };
	type Hook = { id: number; name: string; site: string; events: string[]; lastAt?: string; lastError?: string; retryAt?: string };

	let keys = $state<Key[] | null>(null);
	let hooks = $state<Hook[] | null>(null);
	let triggers = $state<string[]>([]);
	const load = async () => {
		const [k, h] = await Promise.all([api<Key[]>('GET', '/apikeys'), api<{ webhooks: Hook[]; triggers: string[] }>('GET', '/webhooks')]);
		keys = k;
		hooks = h.webhooks;
		triggers = h.triggers;
	};
	$effect(() => {
		load();
	});

	const scopeText = { read: 'Read: libraries, profiles, request status, file changes', requests: 'Requests: read, and add titles and search for them' };
	const label: Record<string, string> = {
		import: 'On Import',
		upgrade: 'On Upgrade',
		rename: 'On Rename',
		fileDelete: 'On File Delete',
		delete: 'On Series or Movie Delete'
	};
	const hint: Record<string, string> = {
		import: 'A download or manual import added a file',
		upgrade: 'An import replaced a file with a better one',
		rename: 'Files or a folder were renamed or moved',
		fileDelete: 'A file was deleted or found missing',
		delete: 'A series or movie was deleted'
	};

	// keys
	let newKey = $state<{ name: string; key: string } | null>(null);
	let confirmKey = $state<{ key: Key; remove: boolean } | null>(null);
	async function makeKey(k: Key) {
		let res: { key: string } | null = null;
		if (!(await act(async () => (res = await api<{ key: string }>('POST', `/apikeys/${k.name}`))))) return;
		newKey = { name: k.name, key: res!.key };
		load();
	}
	async function removeKey(k: Key) {
		if (await act(() => api('DELETE', `/apikeys/${k.name}`), `${k.name} removed`)) load();
	}
	async function copyKey() {
		if (!newKey) return;
		await navigator.clipboard.writeText(newKey.key);
		toast.success('Copied');
	}

	// webhooks: one dialog to add and edit; the URL is never shown back
	let editing = $state<{ id: number; name: string; url: string; events: string[] } | null>(null);
	let removing = $state<Hook | null>(null);
	let testing = $state(false);
	const add = () => (editing = { id: 0, name: '', url: '', events: ['import', 'upgrade', 'rename', 'fileDelete', 'delete'] });
	const edit = (h: Hook) => (editing = { id: h.id, name: h.name, url: '', events: [...h.events] });
	const toggle = (t: string, on: boolean) => editing && (editing.events = on ? [...editing.events, t] : editing.events.filter((e) => e !== t));
	async function save() {
		if (!editing) return;
		const body = { name: editing.name, url: editing.url, events: editing.events };
		const ok = await act(
			() => (editing!.id ? api('PUT', `/webhooks/${editing!.id}`, body) : api('POST', '/webhooks', body)),
			editing.id ? 'Webhook saved' : 'Webhook added'
		);
		if (!ok) return;
		editing = null;
		load();
	}
	async function test() {
		if (!editing) return;
		testing = true;
		await act(() => api('POST', '/webhooks/test', { id: editing!.id, url: editing!.url }), 'Test event delivered', 'Sending a test event…');
		testing = false;
	}
	async function remove(h: Hook) {
		if (await act(() => api('DELETE', `/webhooks/${h.id}`), `${h.name} removed`)) load();
	}
</script>

<h1 class="text-display-s font-semibold tracking-tight">Integrations</h1>
<p class="mt-1 text-fg-muted">Other services that use ratatosk, and the ones it tells about changes.</p>

<h2 class="mt-8 mb-2 text-heading font-semibold">API keys</h2>
{#if keys}
	{#if keys.length}
		<Table.Root>
			<Table.Header>
				<Table.Row><Table.Head>Name</Table.Head><Table.Head>Scope</Table.Head><Table.Head>Key</Table.Head><Table.Head>Last used</Table.Head><Table.Head></Table.Head></Table.Row>
			</Table.Header>
			<Table.Body>
				{#each keys as k (k.name)}
					<Table.Row>
						<Table.Cell class="font-medium">{k.name}</Table.Cell>
						<Table.Cell><Badge variant={k.scope === 'requests' ? 'warning' : 'muted'} title={scopeText[k.scope]}>{k.scope}</Badge></Table.Cell>
						<Table.Cell>
							{#if k.source === 'env'}
								<span class="flex items-center gap-1.5 text-caption text-fg-muted"><IconLock class="size-3.5" /> From <code>{k.env}</code></span>
							{:else if k.source === 'ui'}
								<Badge variant="success">set</Badge>
							{:else}
								<Badge variant="muted">none</Badge>
							{/if}
						</Table.Cell>
						<Table.Cell class="text-fg-muted">{k.lastUsed ? ago(k.lastUsed) : 'never'}</Table.Cell>
						<Table.Cell class="text-right whitespace-nowrap">
							{#if k.source === 'ui'}
								<Button size="sm" variant="ghost" onclick={() => (confirmKey = { key: k, remove: false })}>Recreate</Button>
								<Button size="icon-sm" variant="ghost" class="text-danger-fg" aria-label="Remove {k.name}" title="Remove"
									onclick={() => (confirmKey = { key: k, remove: true })}><IconTrash /></Button>
							{:else if k.source === ''}
								<Button size="sm" onclick={() => makeKey(k)}>Create</Button>
							{/if}
						</Table.Cell>
					</Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
		<p class="mt-2 text-caption text-fg-muted">Sent as the <code>X-Api-Key</code> header. A key's name and scope come from <code>apiKeys</code> in the config.</p>
	{:else}
		<p class="max-w-xl text-fg-muted">
			No keys. Declare them under <code>apiKeys</code> in the config, each with a name and a scope (<code>read</code> or <code>requests</code>), then
			create them here or set <code>RATATOSK_API_KEY_&lt;NAME&gt;</code>.
		</p>
	{/if}
{/if}

<div class="mt-8 mb-2 flex items-center gap-3">
	<h2 class="text-heading font-semibold">Webhooks</h2>
	<Button size="sm" class="ml-auto" onclick={add}>Add webhook</Button>
</div>
{#if hooks}
	{#if hooks.length}
		<Table.Root>
			<Table.Header>
				<Table.Row><Table.Head>Name</Table.Head><Table.Head>Sends to</Table.Head><Table.Head>Triggers</Table.Head><Table.Head>Last delivery</Table.Head><Table.Head></Table.Head></Table.Row>
			</Table.Header>
			<Table.Body>
				{#each hooks as h (h.id)}
					<Table.Row>
						<Table.Cell class="font-medium">{h.name}</Table.Cell>
						<Table.Cell class="font-mono text-mono-s text-fg-muted">{h.site || '—'}</Table.Cell>
						<Table.Cell>
							<div class="flex flex-wrap gap-1">
								{#each triggers.filter((t) => h.events.includes(t)) as t (t)}<Badge variant="muted">{label[t].replace('On ', '')}</Badge>{/each}
							</div>
						</Table.Cell>
						<Table.Cell class="max-w-xs">
							{#if h.lastError}
								<div class="truncate text-caption text-danger-fg" title={h.lastError}>{h.lastError}</div>
								{#if h.retryAt}<div class="text-caption text-fg-muted">tries again {new Date(h.retryAt).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })}</div>{/if}
							{:else}
								<span class="text-fg-muted">{h.lastAt ? ago(h.lastAt) : 'nothing sent yet'}</span>
							{/if}
						</Table.Cell>
						<Table.Cell class="text-right whitespace-nowrap">
							<Button size="icon-sm" variant="ghost" class="text-fg-muted" aria-label="Edit {h.name}" title="Edit" onclick={() => edit(h)}><IconEdit /></Button>
							<Button size="icon-sm" variant="ghost" class="text-danger-fg" aria-label="Remove {h.name}" title="Remove" onclick={() => (removing = h)}><IconTrash /></Button>
						</Table.Cell>
					</Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
	{:else}
		<p class="max-w-xl text-fg-muted">
			None yet. ratatosk sends what Sonarr and Radarr webhooks send, so a media server's Sonarr or Radarr webhook (Silo's autoscan) takes them as they are.
		</p>
	{/if}
{/if}

<Dialog.Root open={editing !== null} onOpenChange={(o) => !o && (editing = null)}>
	<Dialog.Content class="max-w-md">
		{#if editing}
			<Dialog.Header>
				<Dialog.Title>{editing.id ? 'Edit webhook' : 'Add webhook'}</Dialog.Title>
				<Dialog.Description>Sent as Sonarr and Radarr send their webhooks. Each event is sent once, in order; one that fails is sent again later.</Dialog.Description>
			</Dialog.Header>
			<form id="webhook" class="flex flex-col gap-4" onsubmit={(e) => (e.preventDefault(), save())}>
				<div class="grid gap-1.5">
					<Label for="wh-name">Name</Label>
					<Input id="wh-name" bind:value={editing.name} placeholder="Silo" autocomplete="off" />
				</div>
				<div class="grid gap-1.5">
					<Label for="wh-url">URL</Label>
					<Input id="wh-url" type="url" bind:value={editing.url} autocomplete="off"
						placeholder={editing.id ? 'Set: type to replace' : 'https://silo.example.com/api/v2/autoscan/webhooks/…'} />
					<p class="text-caption text-fg-muted">Stored encrypted and never shown again: it often holds a token.</p>
				</div>
				<fieldset class="grid gap-2">
					<legend class="mb-1 text-control font-medium">Triggers</legend>
					{#each triggers as t (t)}
						<Label class="flex items-start gap-2 font-normal">
							<Checkbox class="mt-0.5" checked={editing.events.includes(t)} onCheckedChange={(c) => toggle(t, !!c)} />
							<span><span class="font-medium">{label[t]}</span><span class="block text-caption text-fg-muted">{hint[t]}</span></span>
						</Label>
					{/each}
				</fieldset>
			</form>
			<Dialog.Footer>
				<Button variant="ghost" class="mr-auto" disabled={testing || (!editing.id && !editing.url.trim())} onclick={test}>Test</Button>
				<Button variant="ghost" onclick={() => (editing = null)}>Cancel</Button>
				<Button type="submit" form="webhook" disabled={!editing.name.trim() || !editing.events.length || (!editing.id && !editing.url.trim())}>Save</Button>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>

<Confirm open={removing !== null} title="Remove {removing?.name}?" action="Remove" destructive onconfirm={() => (removing && remove(removing), (removing = null))}>
	It stops getting events at once.
</Confirm>

<Confirm open={confirmKey !== null} title={confirmKey?.remove ? `Remove ${confirmKey.key.name}?` : `Recreate ${confirmKey?.key.name}?`}
	action={confirmKey?.remove ? 'Remove' : 'Recreate'} destructive
	onconfirm={() => (confirmKey && (confirmKey.remove ? removeKey(confirmKey.key) : makeKey(confirmKey.key)), (confirmKey = null))}>
	The old key stops working at once{confirmKey?.remove ? '' : ', and the new one is shown once'}.
</Confirm>

<Dialog.Root open={newKey !== null} onOpenChange={(o) => !o && (newKey = null)}>
	<Dialog.Content class="max-w-md">
		<Dialog.Header>
			<Dialog.Title>{newKey?.name}</Dialog.Title>
			<Dialog.Description>Copy it now: it is not shown again.</Dialog.Description>
		</Dialog.Header>
		<Input readonly value={newKey?.key ?? ''} class="font-mono" onfocus={(e) => e.currentTarget.select()} />
		<Dialog.Footer>
			<Button variant="ghost" onclick={() => (newKey = null)}>Close</Button>
			<Button onclick={copyKey}>Copy</Button>
		</Dialog.Footer>
	</Dialog.Content>
</Dialog.Root>
