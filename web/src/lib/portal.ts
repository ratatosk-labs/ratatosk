/** Moves an element to <body>: fixed bars inside <main> would be placed by its backdrop filter, not the window. */
export function portal(node: HTMLElement) {
	document.body.appendChild(node);
	return { destroy: () => node.remove() };
}
