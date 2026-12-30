import { createContext, useContext } from "react";

/**
 * The part of the desktop window a page takes. A card opened from the page dims and covers only that part, so the rail and
 * a chat beside the page stay usable. Without a pane a card covers the whole window.
 */
const DialogPane = createContext<HTMLElement | null>(null);

export const DialogPaneProvider = DialogPane.Provider;
export const useDialogPane = () => useContext(DialogPane);
