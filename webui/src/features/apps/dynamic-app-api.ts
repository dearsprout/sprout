import { APIError } from "@/client/api";
import { sha256 } from "./sha256";
import { term } from "../../lib/skin-theme.ts";

const entryName = "index.html";
const entryMediaType = "text/html; charset=utf-8";
const entryLimit = 256 * 1024;
const digestPattern = /^[0-9a-f]{64}$/;
const requestIDPattern = /^[A-Za-z0-9_-]{1,128}$/;
const namePattern = /^[a-z][a-z0-9_]{0,63}$/;
const argsLimit = 32 * 1024;

type DynamicResource = { name: string; mediaType: string; size: number; sha256: string };

export type DynamicPublication = {
  appId: string;
  kind: "dynamic_page";
  version: string;
  title: string;
  entry: string;
  resources: [DynamicResource];
  publishedAt: string;
  revision: number;
};

type RequestScope = { appId: string; version: string };
type RequestBody = { id: string; name: string; args: Record<string, unknown> };
type DynamicCall = RequestBody & ({ kind: "query" } | { kind: "action"; actionCallId: string });
type DynamicTaskRequest = { id: string; kind: "task"; taskId: string };
type DynamicRequest = DynamicCall | DynamicTaskRequest;

export type DynamicTaskHandle = { taskId: string; agentId: string; messageId: string };
export type DynamicTaskStatus = DynamicTaskHandle & {
  status: "queued" | "running" | "completed" | "failed";
  returnContractStatus: "pending" | "satisfied" | "unsatisfied";
  expectedAction: string;
  completedAction?: string;
  revision?: number;
  failureReason?: string;
};
export type DynamicReceipt = { data: unknown; revision: number; invalidatedQueries?: string[]; task?: DynamicTaskHandle };

const scheduleStates = ["active", "paused", "completed", "stale"] as const;
const scheduleRunStates = ["running", "succeeded", "failed"] as const;
const scheduleRunsPageSize = 25;

export type DynamicSchedule = {
  id: string;
  action: string;
  status: typeof scheduleStates[number];
  runAt?: string;
  cron?: string;
  timeZone: string;
  nextRunAt?: string;
  maxRuns?: number;
  scheduledRuns: number;
};

export type DynamicScheduleRun = {
  scheduledAt: string;
  startedAt: string;
  finishedAt?: string;
  status: typeof scheduleRunStates[number];
  attempts: number;
  error?: string;
};

export function isDynamicRecord(input: unknown): input is Record<string, unknown> {
  return input !== null && typeof input === "object" && Object.getPrototypeOf(input) === Object.prototype;
}

export function isDynamicRevision(input: unknown): input is number {
  return typeof input === "number" && Number.isSafeInteger(input) && input >= 0;
}

export function isDynamicVersion(input: unknown): input is string {
  return typeof input === "string" && digestPattern.test(input);
}

export function isDynamicRequestID(input: unknown): input is string {
  return typeof input === "string" && requestIDPattern.test(input);
}

export function isDynamicQueryList(input: unknown): input is string[] {
  return Array.isArray(input) && input.length <= 32 &&
    input.every((name) => typeof name === "string" && namePattern.test(name));
}

function dynamicPath(id: string) {
  return `/api/v1/apps/${encodeURIComponent(id)}/dynamic`;
}

function versionedPath(scope: RequestScope) {
  return `${dynamicPath(scope.appId)}/${encodeURIComponent(scope.version)}`;
}

async function fetchDynamic(path: string, signal: AbortSignal, method: "GET" | "POST" | "PATCH" | "DELETE" = "GET", body?: string) {
  const response = await fetch(path, {
    signal, cache: "no-store", credentials: "same-origin", mode: "same-origin", redirect: "error", referrerPolicy: "same-origin",
    method, ...(body === undefined ? {} : { headers: { "Content-Type": "application/json" }, body }),
  });
  if (!response.ok) {
    const error: unknown = await response.json().catch(() => null);
    const result = isDynamicRecord(error) ? error : {};
    const message = typeof result.error === "string" ? result.error : `${term.app}请求失败。`;
    const code = typeof result.code === "string" ? result.code : undefined;
    throw new APIError(message, response.status, code);
  }
  return response;
}

function schedulePath(appID: string, id?: string) {
  const base = `${dynamicPath(appID)}/schedules`;
  return id === undefined ? base : `${base}/${encodeURIComponent(id)}`;
}

function isOneOf<T extends string>(value: unknown, values: readonly T[]): value is T {
  return typeof value === "string" && values.some((entry) => entry === value);
}

function isTimestamp(value: unknown): value is string {
  return typeof value === "string" && Number.isFinite(Date.parse(value));
}

function readSchedule(value: unknown, appID: string): DynamicSchedule {
  if (!isDynamicRecord(value) || value.appId !== appID || !isDynamicRequestID(value.id) || !isDynamicVersion(value.version) ||
      !isOneOf(value.status, scheduleStates) || typeof value.action !== "string" || !namePattern.test(value.action) ||
      typeof value.timeZone !== "string" || !value.timeZone ||
      (value.runAt === undefined) === (value.cron === undefined) ||
      (value.runAt !== undefined && !isTimestamp(value.runAt)) ||
      (value.cron !== undefined && (typeof value.cron !== "string" || !value.cron)) ||
      (value.nextRunAt !== undefined && !isTimestamp(value.nextRunAt)) ||
      (value.maxRuns !== undefined && (!isDynamicRevision(value.maxRuns) || value.maxRuns === 0)) ||
      !isDynamicRevision(value.scheduledRuns)) {
    throw new Error("Unexpected dynamic app schedule");
  }
  return {
    id: value.id, action: value.action, status: value.status, timeZone: value.timeZone, scheduledRuns: value.scheduledRuns,
    runAt: value.runAt, cron: value.cron, nextRunAt: value.nextRunAt, maxRuns: value.maxRuns,
  };
}

export async function readDynamicSchedules(appID: string, signal: AbortSignal): Promise<DynamicSchedule[]> {
  const response = await fetchDynamic(schedulePath(appID), signal);
  const result: unknown = await response.json();
  if (!Array.isArray(result)) throw new Error("Unexpected dynamic app schedules");
  return result.map((value) => readSchedule(value, appID));
}

export async function pauseDynamicSchedule(appID: string, id: string, paused: boolean, signal: AbortSignal) {
  const response = await fetchDynamic(schedulePath(appID, id), signal, "PATCH", JSON.stringify({ paused }));
  const schedule = readSchedule(await response.json(), appID);
  if (schedule.id !== id) throw new Error("Unexpected dynamic app schedule ID");
  return schedule;
}

export async function deleteDynamicSchedule(appID: string, id: string, signal: AbortSignal) {
  await fetchDynamic(schedulePath(appID, id), signal, "DELETE");
}

function readScheduleRun(value: unknown): DynamicScheduleRun {
  if (!isDynamicRecord(value) || !isOneOf(value.status, scheduleRunStates) || !isTimestamp(value.scheduledAt) ||
      !isTimestamp(value.startedAt) || (value.finishedAt !== undefined && !isTimestamp(value.finishedAt)) ||
      !isDynamicRevision(value.attempts) || value.attempts === 0 ||
      (value.error !== undefined && typeof value.error !== "string")) {
    throw new Error("Unexpected dynamic app schedule run");
  }
  return {
    scheduledAt: value.scheduledAt, startedAt: value.startedAt, finishedAt: value.finishedAt,
    status: value.status, attempts: value.attempts, error: value.error,
  };
}

export async function readDynamicScheduleRuns(appID: string, id: string, cursor: string | undefined, signal: AbortSignal) {
  const query = new URLSearchParams({ limit: String(scheduleRunsPageSize) });
  if (cursor) query.set("cursor", cursor);
  const response = await fetchDynamic(`${schedulePath(appID, id)}/runs?${query}`, signal);
  const result: unknown = await response.json();
  if (!isDynamicRecord(result) || !Array.isArray(result.runs) || (result.nextCursor !== undefined && typeof result.nextCursor !== "string")) {
    throw new Error("Unexpected dynamic app schedule runs");
  }
  return { runs: result.runs.map(readScheduleRun), nextCursor: result.nextCursor };
}

function validResource(value: unknown): value is DynamicResource {
  return isDynamicRecord(value) && value.name === entryName && value.mediaType === entryMediaType &&
    typeof value.size === "number" && Number.isSafeInteger(value.size) && value.size > 0 &&
    value.size <= entryLimit && typeof value.sha256 === "string" && digestPattern.test(value.sha256);
}

export async function readDynamicApp(id: string, signal: AbortSignal): Promise<DynamicPublication> {
  const response = await fetchDynamic(dynamicPath(id), signal);
  const publication: unknown = await response.json();
  if (!isDynamicRecord(publication) || publication.appId !== id || publication.kind !== "dynamic_page" ||
      !isDynamicVersion(publication.version) || typeof publication.title !== "string" || !publication.title.trim() ||
      publication.entry !== entryName || typeof publication.publishedAt !== "string" || !isDynamicRevision(publication.revision) ||
      !Array.isArray(publication.resources) || publication.resources.length !== 1 || !validResource(publication.resources[0])) {
    throw new Error("Unexpected dynamic app publication");
  }
  return {
    appId: id, kind: "dynamic_page", version: publication.version, title: publication.title, entry: entryName,
    resources: [publication.resources[0]], publishedAt: publication.publishedAt, revision: publication.revision,
  };
}

async function readBoundedResource(response: Response, size: number) {
  const reader = response.body?.getReader();
  if (!reader) throw new Error("Dynamic app resource is empty");
  const bytes = new Uint8Array(size);
  let offset = 0;
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      if (offset + value.length > size) throw new Error("Dynamic app resource exceeds its declared size");
      bytes.set(value, offset);
      offset += value.length;
    }
    if (offset !== size) throw new Error("Dynamic app resource size does not match");
    return bytes;
  } catch (error) {
    void reader.cancel().catch(() => {});
    throw error;
  } finally {
    reader.releaseLock();
  }
}

export async function readDynamicDocument(publication: DynamicPublication, signal: AbortSignal) {
  const [entry] = publication.resources;
  const prefix = versionedPath(publication);
  const response = await fetchDynamic(`${prefix}/resources/${entryName}`, signal);
  const bytes = await readBoundedResource(response, entry.size);
  const actual = Array.from(await sha256(bytes), (byte) => byte.toString(16).padStart(2, "0")).join("");
  signal.throwIfAborted();
  if (actual !== entry.sha256) throw new Error("Dynamic app resource digest does not match");
  return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
}

export function readDynamicRequest(input: unknown): DynamicRequest | undefined {
  if (!isDynamicRecord(input) || input.type !== "request" || !isDynamicRequestID(input.id)) return;
  if (input.kind === "task") {
    if (isDynamicRequestID(input.taskId) && Object.keys(input).length === 4) {
      return { id: input.id, kind: "task", taskId: input.taskId };
    }
    return;
  }
  if (typeof input.name !== "string" || !namePattern.test(input.name) || !isDynamicRecord(input.args)) return;
  const request = { id: input.id, name: input.name, args: input.args };
  if (input.kind === "query" && !Object.hasOwn(input, "actionCallId")) return { ...request, kind: "query" };
  if (input.kind === "action" && isDynamicRequestID(input.actionCallId)) return { ...request, kind: "action", actionCallId: input.actionCallId };
}

function requestJSON(request: DynamicCall) {
  try {
    if (new TextEncoder().encode(JSON.stringify(request.args)).byteLength <= argsLimit) {
      return request.kind === "query"
        ? JSON.stringify({ query: request.name, args: request.args })
        : JSON.stringify({ action: request.name, args: request.args, actionCallId: request.actionCallId });
    }
  } catch {
    // Structured cloning can produce values that this JSON endpoint does not accept.
  }
  throw new APIError(`无效的${term.app}请求。`, 400, "invalid_request");
}

function taskHandle(value: unknown): DynamicTaskHandle | undefined {
  if (!isDynamicRecord(value) || !isDynamicRequestID(value.taskId) || !isDynamicRequestID(value.messageId) ||
      typeof value.agentId !== "string" || !value.agentId || value.agentId.length > 256) return;
  return { taskId: value.taskId, agentId: value.agentId, messageId: value.messageId };
}

export async function readDynamicTask(scope: RequestScope, taskId: string, signal: AbortSignal): Promise<DynamicTaskStatus> {
  if (!isDynamicRequestID(taskId)) throw new APIError(`无效的${term.app}任务。`, 400, "invalid_task_id");
  const url = `${dynamicPath(scope.appId)}/agent-tasks/${encodeURIComponent(taskId)}?version=${encodeURIComponent(scope.version)}`;
  const response = await fetchDynamic(url, signal);
  const result: unknown = await response.json();
  const handle = taskHandle(result);
  if (!handle || handle.taskId !== taskId || !isDynamicRecord(result) ||
      (result.status !== "queued" && result.status !== "running" && result.status !== "completed" && result.status !== "failed") ||
      (result.returnContractStatus !== "pending" && result.returnContractStatus !== "satisfied" && result.returnContractStatus !== "unsatisfied") ||
      typeof result.expectedAction !== "string" || !namePattern.test(result.expectedAction) ||
      (result.completedAction !== undefined && result.completedAction !== result.expectedAction) ||
      (result.revision !== undefined && !isDynamicRevision(result.revision)) ||
      (result.failureReason !== undefined && typeof result.failureReason !== "string")) {
    throw new Error("Unexpected dynamic app task");
  }
  return {
    ...handle, status: result.status, returnContractStatus: result.returnContractStatus, expectedAction: result.expectedAction,
    ...(result.completedAction !== undefined && { completedAction: result.completedAction }),
    ...(result.revision !== undefined && { revision: result.revision }),
    ...(result.failureReason !== undefined && { failureReason: result.failureReason }),
  };
}

export async function callDynamicApp(scope: RequestScope, request: DynamicCall, signal: AbortSignal): Promise<DynamicReceipt> {
  const endpoint = request.kind === "query" ? "queries" : "actions";
  const response = await fetchDynamic(`${versionedPath(scope)}/${endpoint}`, signal, "POST", requestJSON(request));
  const result: unknown = await response.json();
  if (!isDynamicRecord(result) || !Object.hasOwn(result, "data") || !isDynamicRevision(result.revision) ||
      (result.invalidatedQueries !== undefined && !isDynamicQueryList(result.invalidatedQueries))) {
    throw new Error("Unexpected dynamic app receipt");
  }
  const task = taskHandle(result.task);
  if (result.task !== undefined && (!task || request.kind !== "action")) throw new Error("Unexpected dynamic app task receipt");
  return {
    data: result.data, revision: result.revision,
    ...(result.invalidatedQueries !== undefined && { invalidatedQueries: result.invalidatedQueries }),
    ...(task && { task }),
  };
}

export function dynamicPublicationChanged(error: unknown) {
  return error instanceof APIError && error.code === "publication_changed";
}
