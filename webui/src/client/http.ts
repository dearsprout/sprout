/** Network failures of the browser and public reading: errors, never approval refusals. Unknown codes give undefined. */
export function browserNetworkFailure(code?: string) {
  switch (code) {
    case "destination_address_blocked": return "目标地址不允许访问。";
    case "dns_unavailable": return "域名解析暂不可用。";
    case "proxy_unavailable": return "配置的网络出口暂不可用。";
    default: return undefined;
  }
}

export const base = "/api/v1";

export class APIError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly structured: boolean;
  readonly retryAfter?: string;

  constructor(message: string, status: number, code?: string, structured = true, retryAfter?: string) {
    super(message);
    this.status = status;
    this.code = code;
    this.structured = structured;
    this.retryAfter = retryAfter;
  }
}

export async function fetchAPI(path: string, init?: RequestInit, acceptNotModified = false) {
  let response: Response;
  try {
    response = await fetch(base + path, init);
  } catch (error) {
    if (init?.signal?.aborted) throw error;
    throw new ConnectionError("无法连接 Sprout 服务。", { cause: error });
  }
  if (acceptNotModified && response.status === 304) return response;
  if (!response.ok) {
    const result: { error?: string; code?: string } | null = await response.json().catch(() => null);
    throw new APIError(browserNetworkFailure(result?.code) || result?.error || `请求失败（${response.status}）`, response.status, result?.code, result !== null,
      response.headers.get("Retry-After") ?? undefined);
  }
  return response;
}

export class ConnectionError extends Error {}

export function isConnectionFailure(error: unknown) {
  return error instanceof ConnectionError || error instanceof APIError && error.status >= 500;
}

export async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetchAPI(path, init);
  if (response.status === 204 || response.headers.get("Content-Length") === "0") return undefined as T;
  try {
    return await response.json();
  } catch (error) {
    if (error instanceof TypeError && !init?.signal?.aborted) throw new ConnectionError("Sprout 服务连接已中断。", { cause: error });
    throw error;
  }
}

export function json(method: "POST" | "PUT" | "PATCH" | "DELETE", body?: object): RequestInit {
  return body
    ? { method, headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) }
    : { method };
}

export async function downloadDocument(path: string, mediaType: string, signal?: AbortSignal) {
  const response = await fetchAPI(path, {
    signal, cache: "no-store", mode: "same-origin", redirect: "error", headers: { Accept: mediaType },
  });
  if (response.status !== 200 || response.headers.get("Content-Type")?.split(";")[0].trim().toLowerCase() !== mediaType) {
    throw new Error(mediaType === "application/pdf" ? "服务没有返回有效的 PDF。" : "服务没有返回有效的 Markdown 文件。");
  }
  const blob = await response.blob();
  if (mediaType === "application/pdf" && blob.size === 0) throw new Error("服务返回了空的 PDF。");
  return { blob, disposition: response.headers.get("Content-Disposition") };
}

export function list<T>(path: string, signal?: AbortSignal) {
  return request<T[]>(path, { signal });
}

export function sessionPath(sessionID: string) {
  return `/sessions/${encodeURIComponent(sessionID)}`;
}

export function assistantStatusPath(id: string) {
  return sessionPath(id) + "/assistant-status";
}

export function newRequestID() {
  return Array.from(crypto.getRandomValues(new Uint8Array(16)), (byte) =>
    byte.toString(16).padStart(2, "0"),
  ).join("");
}
