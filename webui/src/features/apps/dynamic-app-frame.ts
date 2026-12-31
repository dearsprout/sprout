import appTheme from "../../../../internal/features/apps/contract/sprout-app.js?raw";
import appCSS from "../../../../internal/features/apps/contract/sprout-app.css?raw";
import bridge from "../../../../internal/features/apps/contract/bridge.js?raw";
import { sha256 } from "./sha256";

// Require a document prefix made of actual tags, rather than matching <head> inside a
// comment, another tag's quoted attribute, or script text.
const documentHead = /^<!doctype html>[\t\n\r ]*(?:<html(?: lang="[A-Za-z0-9-]{1,35}")?>[\t\n\r ]*)?<head>/;
const offlinePolicy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data:; font-src data:; connect-src 'none'; base-uri 'none'; form-action 'none'; object-src 'none'; worker-src 'none'";
const encoder = new TextEncoder();

export type DynamicFrame = { pageNonce: string; html: string };
/** Space the page leaves free at its top and bottom edges, in CSS pixels (iOS `sprout.app.insets`). */
export type DynamicInsets = import("./app-frame-shell").AppInsets;

const inset = (value: number) => Number.isFinite(value) ? Math.max(0, Math.round(value * 100) / 100) : 0;

/**
 * iOS DynamicAppPage: a page that runs under the bars gets the bars' extent as padding of its root, so its own
 * background still fills the screen. The host updates the values with a `sprout.app.insets` message.
 */
function insetBootstrap(insets: DynamicInsets) {
  const style = `<style>:root{--sprout-safe-top:${inset(insets.top)}px;--sprout-safe-bottom:${inset(insets.bottom)}px}` +
    "html{box-sizing:border-box;padding-top:var(--sprout-safe-top)!important;padding-bottom:var(--sprout-safe-bottom)!important}</style>";
  return style;
}

function nonce() {
  return Array.from(crypto.getRandomValues(new Uint8Array(24)), (byte) => byte.toString(16).padStart(2, "0")).join("");
}

function base64(input: Uint8Array) {
  return btoa(String.fromCharCode(...input));
}

function attribute(value: string) {
  return value.replaceAll("&", "&amp;").replaceAll('"', "&quot;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
}

function embedDocument(documentHTML: string, pageNonce: string) {
  // Keep the policy on the document that owns the generated frame so it also
  // applies when that frame navigates itself. Only the trusted shell has our origin.
  const relay = `
    const pageNonce = '${pageNonce}';
    let ready = false;
    let connected = false;
    let loaded = false;
    document.addEventListener('load', (event) => {
      if (event.target !== document.getElementById('publication')) return;
      if (loaded) parent.postMessage({ type: 'sprout.app.frame_left', pageNonce }, window.origin);
      loaded = true;
    }, true);
    window.addEventListener('message', (event) => {
      const publication = document.getElementById('publication')?.contentWindow;
      if (!publication || event.data?.pageNonce !== pageNonce) return;
      if (event.source === publication && event.origin === 'null' && event.data.type === 'sprout.app.ready' && !ready) {
        ready = true;
        parent.postMessage({ type: 'sprout.app.ready', pageNonce }, window.origin);
      } else if (event.source === parent && event.origin === window.origin && ready && !connected &&
                 event.data.type === 'sprout.app.connect' && event.ports.length === 1) {
        connected = true;
        publication.postMessage(event.data, '*', event.ports);
      } else if (event.source === publication && event.data.type === 'sprout.app.background' && typeof event.data.color === 'string') {
        parent.postMessage({ type: 'sprout.app.background', pageNonce, color: event.data.color }, window.origin);
      } else if (event.source === parent && event.origin === window.origin && event.data.type === 'sprout.app.theme') {
        publication.postMessage({ type: 'sprout.app.theme', pageNonce, theme: event.data.theme, accent: event.data.accent }, '*');
      } else if (event.source === parent && event.origin === window.origin && event.data.type === 'sprout.app.insets' &&
                 Number.isFinite(event.data.top) && Number.isFinite(event.data.bottom)) {
        publication.postMessage({ type: 'sprout.app.insets', pageNonce, top: event.data.top, bottom: event.data.bottom, hasTabBar: event.data.hasTabBar === true }, '*');
      }
    });`;
  // Native submit events are used by the page's local validation and bridge.
  // The trusted form-action policy still denies network form submissions.
  return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="referrer" content="no-referrer"><meta http-equiv="Content-Security-Policy" content="${offlinePolicy}; frame-src about:"><style>html,body{width:100%;height:100%;margin:0}iframe{display:block;width:100%;height:100%;border:0}</style><script>${relay}</script></head><body><iframe id="publication" title="动态空间内容" sandbox="allow-scripts allow-forms" referrerpolicy="no-referrer" srcdoc="${attribute(documentHTML)}"></iframe></body></html>`;
}

export async function dynamicFrame(documentHTML: string, insets?: DynamicInsets, accent = ""): Promise<DynamicFrame> {
  const prefix = documentHead.exec(documentHTML)?.[0];
  if (!prefix || /<\/script/i.test(bridge)) throw new Error("Invalid dynamic page document");
  // A detached template document is inert. Read only script text for the CSP;
  // leave the published HTML untouched apart from the trusted prefix insertion.
  const template = document.createElement("template");
  template.innerHTML = documentHTML;
  const scripts = Array.from(template.content.querySelectorAll("script"));
  if (scripts.length > 32 || scripts.some((script) =>
    script.hasAttribute("src") || script.hasAttribute("href") || script.hasAttribute("xlink:href"))) {
    throw new Error("Invalid dynamic page scripts");
  }
  const hashes = await Promise.all(scripts.map(async (script) => {
    const digest = await sha256(encoder.encode(script.textContent ?? ""));
    return `'sha256-${base64(digest)}'`;
  }));
  const pageNonce = nonce();
  const cspNonce = nonce();
  // Intersect the inline-only policy with an allowlist for this document's scripts.
  // The first policy still denies external scripts, including nonce/SRI-tagged loads.
  const scriptPolicy = [`script-src 'nonce-${cspNonce}'`, ...new Set(hashes)].join(" ");
  const padding = insets && insetBootstrap(insets);
  const theme = document.documentElement.dataset.theme === "dark" ? "dark" : "light";
  const bootstrap = `<meta http-equiv="Content-Security-Policy" content="${offlinePolicy}; frame-src 'none'"><meta http-equiv="Content-Security-Policy" content="${scriptPolicy}"><style data-sprout-app>${appCSS}</style>${padding ?? ""}<script nonce="${cspNonce}" data-accent="${attribute(accent)}" data-sprout-app-nonce="${pageNonce}">document.documentElement.dataset.theme='${theme}';${appTheme}${bridge}</script>`;
  return { pageNonce, html: embedDocument(prefix + bootstrap + documentHTML.slice(prefix.length), pageNonce) };
}
