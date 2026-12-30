/**
 * Light tap feedback. Android Chrome and similar expose vibration. iOS Safari has no haptics
 * API; from 18 to 26.4 it plays the system tick when a native switch toggles, so a hidden switch is toggled instead; that only
 * works inside a user gesture, which is where this is called. Elsewhere nothing happens and nothing visual
 * replaces it. Returns whether feedback was requested.
 */
export function tapHaptic(): boolean {
  if (typeof navigator === "undefined") return false;
  if (typeof navigator.vibrate === "function") {
    try { return navigator.vibrate(8); } catch { return false; }
  }
  return switchTick();
}

const appleTouch = () => /iP(hone|ad|od)/u.test(navigator.userAgent) || (navigator.platform === "MacIntel" && navigator.maxTouchPoints > 1);

function switchTick() {
  if (typeof document === "undefined" || !document.body || !appleTouch()) return false;
  const label = document.createElement("label");
  label.setAttribute("aria-hidden", "true");
  label.style.cssText = "position:fixed;width:0;height:0;overflow:hidden;opacity:0;pointer-events:none";
  const input = document.createElement("input");
  input.type = "checkbox";
  input.setAttribute("switch", "");
  input.tabIndex = -1;
  label.append(input);
  // Nothing outside reacts to this toggle.
  label.addEventListener("click", (event) => event.stopPropagation());
  input.addEventListener("change", (event) => event.stopPropagation());
  document.body.append(label);
  try { label.click(); } finally { label.remove(); }
  return true;
}
