import { ArrowUpRight, ChevronsUpDown } from "@/components/ui/icons";
import { Loading } from "@/components/ui/feedback";
import { QRCodeSVG } from "qrcode.react";
import { useEffect, useId, useRef, useState, type FormEvent } from "react";
import { api, APIError, type Connector, type ConnectorSignIn, type SignInState } from "@/client/api";
import { Spinner, sheetAction } from "@/components/ui/bottom-sheet";
import { cn } from "@/lib/utils";

type Props<T extends "credential" | "sign_in"> = {
  id: string;
  connection: Extract<Connector["connection"], { type: T }>;
  refresh: () => void;
};

const secondary = "text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]";
const problem = "text-[13px] leading-[18px] text-[#c02038] dark:text-[#ff5a66]";
const box = "rounded-[16px] bg-[#ececec] dark:bg-[#3b3b3b]";
const link = "flex min-h-12 w-full items-center justify-center gap-1.5 rounded-full bg-[#ececec] px-5 text-[17px] text-[#0264d4] dark:bg-[#3b3b3b] dark:text-[#1493ff]";

function Steps({ steps }: { steps: string[] }) {
  return steps.length > 0 && <ol className="flex flex-col gap-2.5">
    {steps.map((step, index) => <li key={step} className="flex gap-2.5">
      <span aria-hidden="true" className="grid size-[22px] shrink-0 place-items-center rounded-full bg-[#0264d4]/12 text-[13px] font-semibold tabular-nums text-[#0264d4] dark:bg-[#1493ff]/12 dark:text-[#1493ff]">{index + 1}</span>
      <span className="min-w-0 flex-1 wrap-anywhere">{step}</span>
    </li>)}
  </ol>;
}

function failureMessage(error: unknown) {
  if (error instanceof APIError && ["credential_rejected", "provider_unreachable"].includes(error.code ?? "")) {
    return error.message;
  }
  return "暂时无法确认连接结果，请检查网络后重试。";
}

export function CredentialForm({ id, connection, refresh, disabled = false, onPending }: Props<"credential"> & {
  disabled?: boolean; onPending?: (pending: boolean) => void;
}) {
  const prefix = useId();
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState("");
  const [variant, setVariant] = useState("");
  const [complete, setComplete] = useState(false);
  const element = useRef<HTMLFormElement>(null);
  const chosen = connection.variants?.find(item => item.id === variant);
  const form = connection.variants?.length ? chosen : connection;
  const locked = pending || disabled;
  useEffect(() => { onPending?.(pending); }, [pending, onPending]);

  function control(field: string) {
    return element.current!.elements.namedItem(field) as HTMLInputElement | HTMLTextAreaElement;
  }
  const filled = () => Boolean(form?.fields?.every(field => control(field.id).value.trim()));

  async function submit(event?: FormEvent<HTMLFormElement>) {
    event?.preventDefault();
    if (locked || !form?.fields?.length) return;
    const fields: Record<string, string> = {};
    for (const field of form.fields) {
      fields[field.id] = control(field.id).value.trim();
      if (!fields[field.id]) {
        setFailure("请填写" + field.label);
        control(field.id).focus();
        return;
      }
    }
    for (const field of form.fields) {
      if (field.kind === "secret" || field.kind === "multiline") control(field.id).value = "";
    }
    setComplete(false);
    setFailure("");
    setPending(true);
    try {
      const entry = await api.connectorCredential(id, { variant: variant || undefined, fields });
      if (entry.id !== id || entry.needsReauth ||
        (entry.state !== "connected" && entry.connection.type !== "sign_in")) throw new Error();
      refresh();
    } catch (error) {
      setFailure(failureMessage(error));
    } finally {
      setPending(false);
    }
  }

  /** As on iOS, a paste that completes the form is submitted at once. */
  async function paste(field: string) {
    let text = "";
    try { text = (await navigator.clipboard.readText()).trim(); } catch { /* Not allowed: the field takes a normal paste. */ }
    if (!element.current) return;
    if (!text) return control(field).focus();
    control(field).value = text;
    setFailure("");
    setComplete(filled());
    if (filled()) void submit();
  }

  return <form ref={element} className="flex w-full flex-col gap-[18px]" autoComplete="off" aria-busy={pending} onSubmit={submit}
    onInput={() => { setFailure(""); setComplete(filled()); }}>
    {connection.variants?.length ? <label className={`relative flex min-h-[52px] items-center ${box}`}>
      <span className="sr-only">选择你使用的服务</span>
      <select required disabled={locked} className="size-full min-h-[52px] appearance-none rounded-[16px] bg-transparent ps-3.5 pe-10 text-[17px] outline-offset-2 focus-visible:outline-2 focus-visible:outline-sky-700 dark:focus-visible:outline-sky-400"
        value={variant} onChange={event => { setFailure(""); setComplete(false); setVariant(event.target.value); }}>
        <option value="" disabled>选择你使用的服务</option>
        {connection.variants.map(item => <option key={item.id} value={item.id}>{item.label}</option>)}
      </select>
      <ChevronsUpDown aria-hidden="true" className="pointer-events-none absolute end-3.5 size-4 text-[#676c6c] dark:text-[#adadad]" />
    </label> : null}
    {form && <fieldset key={variant} className="flex min-w-0 flex-col gap-[18px]" disabled={locked}>
      <Steps steps={form.steps} />
      {form.helpUrl && <a href={form.helpUrl} target="_blank" rel="noopener noreferrer" className={link}>
        {form.helpLabel || "去获取"}<ArrowUpRight aria-hidden="true" className="size-[18px]" />
      </a>}
      {form.fields?.map(field => {
        const attrs = { name: field.id, id: prefix + field.id, placeholder: field.placeholder, required: true,
          autoComplete: "off", spellCheck: false, autoCapitalize: "none",
          className: "min-w-0 flex-1 resize-none bg-transparent py-3 text-[17px] leading-6 outline-none placeholder:text-[#8a8f8f] dark:placeholder:text-[#8e8e93]" };
        const single = form.fields!.length === 1;
        return <div key={field.id} className="flex flex-col gap-1.5">
          <label htmlFor={attrs.id} className={single ? "sr-only" : secondary}>{field.label}</label>
          <div className={`flex min-h-[52px] items-center gap-2 ps-3.5 pe-2 outline-offset-2 has-[input:focus-visible,textarea:focus-visible]:outline-2 has-[input:focus-visible,textarea:focus-visible]:outline-sky-700 dark:has-[input:focus-visible,textarea:focus-visible]:outline-sky-400 ${box}`}>
            {field.kind === "multiline"
              ? <textarea {...attrs} rows={4} />
              : <input {...attrs} type={field.kind === "secret" ? "password" : field.kind} />}
            {field.kind !== "email" && typeof navigator !== "undefined" && typeof navigator.clipboard?.readText === "function" &&
              <button type="button" aria-label={`粘贴${field.label}`} onClick={() => void paste(field.id)}
                className="min-h-9 shrink-0 rounded-full bg-[#0264d4] px-3.5 text-[15px] font-medium text-white disabled:opacity-50 dark:bg-[#1477dc]">粘贴</button>}
          </div>
        </div>;
      })}
      {failure && <p role="alert" className={problem}>{failure}</p>}
      <button type="submit" className={sheetAction} disabled={!complete} aria-busy={pending} data-testid="connector-credential-submit">
        {pending && <Spinner />}{pending ? "正在验证…" : "连接"}
      </button>
      <p className={secondary}>{connection.note || "这些信息只保存在运行 Sprout 的电脑上，可以随时断开。"}</p>
    </fieldset>}
  </form>;
}

/**
 * The sign-in starts with the card, as on iOS: through the link, by scanning with another phone, or with a code that
 * is copied on the way to the page asking for it. Closing the card before it is finished cancels it.
 */
export function SignInForm({ id, name, connection, refresh }: Props<"sign_in"> & { name: string }) {
  const [attempt, setAttempt] = useState<ConnectorSignIn>();
  const [state, setState] = useState<SignInState>();
  const [failure, setFailure] = useState("");
  const [round, setRound] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    void api.connectorSignIn(id, controller.signal).then((result) => {
      if (controller.signal.aborted) return;
      if (new URL(result.url).protocol !== "https:" || !Number.isFinite(Date.parse(result.expiresAt))) throw new Error();
      setAttempt(result);
      setState("pending");
    }).catch((error: unknown) => {
      if (controller.signal.aborted) return;
      setFailure(error instanceof APIError && error.code === "credential_rejected" ? error.message
        : error instanceof APIError && error.status === 503 ? `暂时连不上${name}，请检查 Sprout 所在设备的网络后重试。` : "暂时无法开始登录，请重试。");
      if (error instanceof APIError && error.code === "credential_rejected") refresh();
    });
    return () => controller.abort();
  }, [id, name, refresh, round]);

  function retry() {
    setFailure("");
    setState(undefined);
    setAttempt(undefined);
    setRound(value => value + 1);
  }

  useEffect(() => {
    if (!attempt) return;
    const controller = new AbortController();
    let timer: number;
    let finished = false;
    const end = (message: string) => { finished = true; controller.abort(); setAttempt(undefined); setFailure(message); };
    const expire = () => end("这次登录已过期。");
    const deadline = window.setTimeout(expire, Math.max(0, Date.parse(attempt.expiresAt) - Date.now()));
    async function poll(key: string) {
      try {
        const result = await api.connectorSignInStatus(id, key, controller.signal);
        if (controller.signal.aborted) return;
        if (result.state === "expired") return expire();
        setState(result.state);
        if (result.state === "connected") {
          finished = true;
          window.clearTimeout(deadline);
          refresh();
          return;
        }
      } catch (error) {
        if (controller.signal.aborted) return;
        // A lost answer is asked for again until the sign-in expires.
        if (error instanceof APIError && error.code === "credential_rejected") { end(error.message); refresh(); return; }
      }
      timer = window.setTimeout(() => void poll(key), 2000);
    }
    void poll(attempt.id);
    return () => {
      controller.abort();
      window.clearTimeout(timer);
      window.clearTimeout(deadline);
      if (!finished) void api.cancelConnectorSignIn(id, attempt.id).catch(() => undefined);
    };
  }, [id, attempt, refresh]);

  return <div className="flex flex-col gap-[18px]">
    <Steps steps={connection.steps} />
    {attempt?.code ? <DeviceCode name={name} code={attempt.code} url={attempt.url} connected={state === "connected"} /> : attempt ? <>
      <a href={attempt.url} target="_blank" rel="noopener noreferrer" className={sheetAction}>{connection.label || "去登录"}</a>
      {connection.signInType === "url" ? <p role="status" className={secondary}>{state === "connected" ? "已连接" : "在打开的页面里确认后，这里会自动完成连接。"}</p> : <div className="flex flex-col items-center gap-2.5">
        <span className="rounded-[16px] bg-white p-3"><QRCodeSVG value={attempt.url} size={180} title={`${name}登录二维码`} /></span>
        <p role="status" className={secondary}>{state === "scanned" ? "已扫码，请在手机上确认。" : state === "connected" ? "已连接" : "也可以用另一台手机扫码。"}</p>
      </div>}
    </> : failure ? <div className="flex flex-col gap-[18px]">
      <p role="alert" className={cn(secondary, "py-2 text-center text-[15px]")}>{failure}</p>
      <button type="button" onClick={retry} className={sheetAction}>重试</button>
    </div> : <Loading label="正在准备登录…" />}
  </div>;
}

function DeviceCode({ name, code, url, connected }: { name: string; code: string; url: string; connected: boolean }) {
  const [copied, setCopied] = useState(false);
  const copy = () => void navigator.clipboard?.writeText(code).then(() => setCopied(true), () => setCopied(false));
  return <div className="flex flex-col gap-[18px]">
    <div className="flex flex-col items-center gap-2 rounded-[16px] bg-black/5 px-4 py-5 dark:bg-white/8">
      <span className={secondary}>验证码</span>
      <strong aria-label={`验证码 ${code.split("").join(" ")}`} data-testid="connector-device-code"
        className="font-mono text-[28px] leading-9 font-semibold tracking-[0.08em] select-all wrap-anywhere">{code}</strong>
      <button type="button" onClick={copy} className="min-h-9 rounded-full px-3.5 text-[15px] text-[#0264d4] dark:text-[#1493ff]">{copied ? "已复制" : "复制"}</button>
    </div>
    <a href={url} target="_blank" rel="noopener noreferrer" onClick={copy} className={sheetAction}>复制并打开登录页</a>
    <p role="status" className={secondary}>{connected ? "已连接" : `在打开的页面里粘贴验证码并确认，这里会自动连接${name}。`}</p>
  </div>;
}
