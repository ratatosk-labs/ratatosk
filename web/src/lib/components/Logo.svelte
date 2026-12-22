<script lang="ts">
	let { class: cls = 'h-6 w-auto' }: { class?: string } = $props();
</script>

<!-- strokes follow the text colour so the mark works in dark mode -->
<svg class={cls} viewBox="25 10 70 100" aria-hidden="true">
	<path d="M60 14 V26" fill="none" stroke="currentColor" stroke-width="7" stroke-linecap="round" />
	<path d="M26 50 Q60 14 94 50 Z" fill="#C4552D" />
	<path d="M34 56 H86 Q86 94 60 106 Q34 94 34 56 Z" fill="none" stroke="currentColor" stroke-width="7" stroke-linejoin="round" />
	<path d="M60 66 V88 M50 78 L60 88 L70 78" fill="none" stroke="currentColor" stroke-width="7" stroke-linecap="round" stroke-linejoin="round" />
</svg>
