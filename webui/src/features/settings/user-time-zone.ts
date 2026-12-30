import { useEffect } from "react";

/** `GET /api/v1/user/time-zone`: `source=default` means no device has reported yet and UTC stands in. */
export interface UserTimeZone {
  timeZone: string;
  source: "default" | "device" | (string & {});
  revision: number;
  updatedAt: string;
}

export type TimeZoneFailure = { kind: "conflict"; current?: UserTimeZone } | { kind: "transport" } | { kind: "other" };

export interface TimeZoneClient {
  read(signal: AbortSignal): Promise<UserTimeZone>;
  write(timeZone: string, revision: number, signal: AbortSignal): Promise<UserTimeZone>;
  classify(error: unknown): TimeZoneFailure;
}

/**
 * The browser's IANA zone, or undefined when it cannot be used. Never a fixed offset, `Local` or a made-up UTC:
 * without a usable zone nothing is reported and the service keeps its value until the next foreground.
 */
export function deviceTimeZone(read: () => string | undefined = () => Intl.DateTimeFormat().resolvedOptions().timeZone) {
  try {
    const zone = read()?.trim();
    if (!zone || /^local$/i.test(zone) || /^[+-]\d/.test(zone) || /^(?:Etc\/)?(?:GMT|UTC)[+-]\d/i.test(zone)) return undefined;
    return zone;
  } catch {
    return undefined;
  }
}

/** A report is needed while the service still uses its stand-in or holds another zone. */
export function needsReport(state: UserTimeZone, zone: string) {
  return state.source !== "device" || state.timeZone !== zone;
}

/**
 * One sync: read the current revision, and only when needed write `{timeZone, revision}`. A conflict takes the
 * other device's value without writing again; a lost response is checked by reading the actual value, never by
 * repeating the write. Returns the service's state as last known, or undefined when this sync is no longer current.
 */
export async function syncUserTimeZone(client: TimeZoneClient, zone: string, signal: AbortSignal, isCurrent: () => boolean) {
  const state = await client.read(signal);
  if (!isCurrent()) return undefined;
  if (!needsReport(state, zone)) return state;
  try {
    return await client.write(zone, state.revision, signal);
  } catch (error) {
    if (signal.aborted || !isCurrent()) return undefined;
    const failure = client.classify(error);
    if (failure.kind === "conflict") return failure.current ?? await client.read(signal);
    if (failure.kind === "transport") return await client.read(signal);
    throw error;
  }
}

/**
 * Reports the browser's time zone for the connected service: when the connection becomes ready and whenever the page
 * returns to view (browsers have no time-zone-change event, so the zone is read again then). Bursts merge into one
 * request; at most one runs at a time; a connection that ends aborts its sync so a late response is dropped. In the
 * macOS app the embedded Web page is the only reporter; the native shell does not report.
 */
export function useUserTimeZoneSync(client: TimeZoneClient, active: boolean) {
  useEffect(() => {
    if (!active) return;
    let running: AbortController | undefined;
    let again = false;
    let timer: number | undefined;
    let ended = false;
    let confirmed: { zone: string; at: number } | undefined;
    const run = () => {
      if (ended || document.hidden) return;
      const zone = deviceTimeZone();
      if (!zone) return;
      if (running) { again = true; return; }
      if (confirmed?.zone === zone && Date.now() - confirmed.at < 30_000) return;
      const controller = new AbortController();
      running = controller;
      const current = () => !ended && !controller.signal.aborted;
      void syncUserTimeZone(client, zone, controller.signal, current).then((state) => {
        if (current() && state && !needsReport(state, zone)) confirmed = { zone, at: Date.now() };
      }).catch(() => { /* The service keeps its value; the next return to the page tries again. */ }).finally(() => {
        if (running === controller) running = undefined;
        if (again && !ended) { again = false; schedule(); }
      });
    };
    const schedule = () => { window.clearTimeout(timer); timer = window.setTimeout(run, 300); };
    const visible = () => { if (!document.hidden) schedule(); };
    schedule();
    document.addEventListener("visibilitychange", visible);
    window.addEventListener("pageshow", visible);
    return () => {
      ended = true;
      running?.abort();
      window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", visible);
      window.removeEventListener("pageshow", visible);
    };
  }, [client, active]);
}
