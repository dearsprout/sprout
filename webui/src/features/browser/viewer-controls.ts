/** Only a stable, passive cloud preview may dismiss its chrome. */
export function mayHideViewerControls(state: {
  cloud: boolean; controller: string; status: string; previewReady: boolean;
  pending: boolean; failed: boolean; panelOpen: boolean; background: boolean;
}) {
  return state.cloud && state.controller === "assistant" && ["ready", "running"].includes(state.status)
    && state.previewReady && !state.pending && !state.failed && !state.panelOpen && !state.background;
}
