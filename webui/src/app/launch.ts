const launch = typeof document === "undefined" ? null : document.getElementById("launch");

/** How long the logo waits for the first messages to get their final form. */
const settleTime = 900;

/** Two frames: the first commits the page, the second shows it. */
const shown = () => new Promise((resolve) => { requestAnimationFrame(() => requestAnimationFrame(resolve)); });

/** Fades out the launch logo of index.html. `settle` is asked once the page is laid out behind it. */
export function dismissLaunch(settle?: () => Promise<unknown>) {
  if (!launch?.isConnected || launch.dataset.leaving !== undefined) return;
  launch.dataset.leaving = "";
  const settled = Promise.race([
    shown().then(settle).catch(() => undefined),
    new Promise((resolve) => { window.setTimeout(resolve, settleTime); }),
  ]);
  void settled.then(shown).then(() => {
    launch.classList.add("opacity-0");
    window.setTimeout(() => launch.remove(), 240);
  });
}

// A page that never settles still shows what it has.
if (launch) window.setTimeout(() => dismissLaunch(), 8000);
