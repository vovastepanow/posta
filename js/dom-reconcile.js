// Update a keyed list without detaching nodes that are already in place.
// Callers supply distinct DOM nodes in the desired order. This preserves
// focus and loaded media when an unchanged row remains on screen.
export function reconcileChildren(parent, nodes) {
    let cursor = parent.firstChild;
    for (const node of nodes) {
        if (node === cursor) {
            cursor = cursor.nextSibling;
        } else {
            parent.insertBefore(node, cursor);
        }
    }
    while (cursor) {
        const next = cursor.nextSibling;
        cursor.remove();
        cursor = next;
    }
}
