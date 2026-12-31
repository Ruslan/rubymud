// Keyboard focus for the map's edit dialogs (add room, stretch / shift).
//
// A browser drops the focus to <body> when the focused element is disabled.
// The dialogs disable their submit button while a request is in flight or a
// preview is pending, and their Escape handler listens on the <dialog>: with
// the focus on <body> Escape did nothing.

// setDisabledKeepingFocus sets a dialog button's disabled state; a focused
// button that becomes disabled first hands the focus to the dialog itself
// (tabIndex -1), so Escape, Tab and Ctrl+Enter keep working.
export function setDisabledKeepingFocus(button: HTMLButtonElement, disabled: boolean, dialog: HTMLElement): void {
  if (disabled && document.activeElement === button) {
    if (dialog.tabIndex < 0 && !dialog.hasAttribute("tabindex")) dialog.tabIndex = -1;
    dialog.focus();
  }
  button.disabled = disabled;
}

// escapeWhenFocusLost closes an open dialog on Escape pressed while the focus
// is on no element (<body>) — whatever else dropped it there. It returns the
// remover, for the dialog's close.
export function escapeWhenFocusLost(isOpen: () => boolean, close: () => void): () => void {
  const onKeydown = (event: KeyboardEvent) => {
    if (event.key !== "Escape" || !isOpen()) return;
    const active = document.activeElement;
    if (active && active !== document.body) return;
    event.preventDefault();
    close();
  };
  document.addEventListener("keydown", onKeydown);
  return () => document.removeEventListener("keydown", onKeydown);
}
