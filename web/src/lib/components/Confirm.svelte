<script lang="ts">
	import * as AlertDialog from '@pocket-id/ui/alert-dialog';
	import type { Snippet } from 'svelte';

	let {
		open = $bindable(false),
		title,
		action = 'Confirm',
		destructive = false,
		onconfirm,
		children
	}: { open: boolean; title: string; action?: string; destructive?: boolean; onconfirm: () => void; children?: Snippet } = $props();
</script>

<AlertDialog.Root bind:open>
	<AlertDialog.Content>
		<AlertDialog.Header>
			<AlertDialog.Title>{title}</AlertDialog.Title>
			{#if children}<AlertDialog.Description>{@render children()}</AlertDialog.Description>{/if}
		</AlertDialog.Header>
		<AlertDialog.Footer>
			<AlertDialog.Cancel>Cancel</AlertDialog.Cancel>
			<AlertDialog.Action class={destructive ? 'bg-danger-fill text-danger-fill-fg' : ''} onclick={() => ((open = false), onconfirm())}>{action}</AlertDialog.Action>
		</AlertDialog.Footer>
	</AlertDialog.Content>
</AlertDialog.Root>
