import { fileSize } from "@/lib/file-size";
import { CircleMinus } from "lucide-react";
import { useEffect, useState } from "react";
import type { ReactNode } from "react";
import { APIError, api } from "@/client/api";
import type { Identity, MailboxApproval, MailboxMessage, MailboxPage, MailboxProvider, MailboxState, MailboxThread } from "@/client/api";
import { errorMessage } from "@/client/format";
import { OptionRow } from "@/components/ui/option-row";
import { ConfirmSheet, sheetAction, sheetCancel, Spinner } from "@/components/ui/bottom-sheet";
import { Button } from "@/components/ui/button";
import { Failure, Loading } from "@/components/ui/feedback";
import { Field, FieldDescription, FieldLabel } from "@/components/ui/field";
import { FormSheet } from "@/components/ui/form-sheet";
import { Glyph } from "@/components/ui/glyph";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { Textarea } from "@/components/ui/textarea";
import { usePanelRecords } from "@/features/activity/use-panel-records";
import { AvatarPortrait } from "@/features/identity/portrait";
import { cn } from "@/lib/utils";
import { isAddress, joined, mailDay, mailStamp, mailStatus, ownersProblem, parseAddresses, replyStatus, subjectText } from "./mail-text";

const mailEvents = ["mailbox.updated", "mailbox.thread_updated"] as const;
const note = "text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]";
const card = "rounded-[21px] bg-white p-4 dark:bg-[#323232]";
const danger = "text-[#c02038] dark:text-[#ff5a66]";
/** Choices in a form look like the rows of the settings. */
const optionField = "min-h-11 rounded-lg border border-stone-300 bg-white px-3 py-1 text-base md:text-sm dark:border-[#484848] dark:bg-[#262626]";

interface MailboxRecords { seq: number; state: MailboxState; threads: MailboxPage }

/** 已申请新邮箱，还没有填写验证码。 */
const isPending = (state: MailboxState) => state.state === "pending_verification";
const isBound = (state: MailboxState) => state.state !== "unbound" && !isPending(state);

/** 先取事件序号再读内容，读取期间的变化会随事件补上。 */
async function readMailbox(signal: AbortSignal, shown?: MailboxRecords): Promise<MailboxRecords> {
  const seq = await api.panelSeq(signal);
  const state = await api.mailbox(signal);
  let threads: MailboxPage = { items: [] };
  if (isBound(state)) {
    threads = await api.mailThreads(undefined, signal);
    while (threads.nextCursor && (threads.items?.length ?? 0) < (shown?.threads.items?.length ?? 0)) {
      threads = appendThreads(threads, await api.mailThreads(threads.nextCursor, signal));
    }
  }
  return { seq, state, threads };
}

function appendThreads(shown: MailboxPage, page: MailboxPage): MailboxPage {
  const known = new Set(shown.items?.map((item) => item.id));
  return { items: [...shown.items, ...page.items.filter((item) => !known.has(item.id))], nextCursor: page.nextCursor };
}

/** 助理面板的「邮箱」：没有绑定时说明用途，绑定后显示连接状态和邮件往来。 */
export function MailboxPanel({ avatar }: { avatar: Identity["avatar"] }) {
  const { data, error, refresh, show, latest } = usePanelRecords<MailboxRecords>("mailbox", mailEvents, readMailbox);
  const [open, setOpen] = useState<"signup" | "bind" | "settings">();
  const [thread, setThread] = useState<string>();
  const [reading, setReading] = useState(false);
  const [moreFailed, setMoreFailed] = useState(false);

  if (!data) return error ? <div className="flex flex-col items-start gap-2"><Failure message="暂时无法读取邮箱。" />
    <Button type="button" variant="quiet" onClick={() => void refresh()}>重试</Button></div> : <Loading label="正在读取邮箱" />;

  const { state, threads } = data;
  const changed = (next: MailboxState) => {
    if (latest.current) show({ ...latest.current, state: next });
    void refresh();
  };
  const items = threads.items;

  async function loadMore(cursor: string) {
    setReading(true);
    setMoreFailed(false);
    try {
      const page = await api.mailThreads(cursor);
      if (latest.current?.threads.nextCursor === cursor) show({ ...latest.current, threads: appendThreads(latest.current.threads, page) });
    } catch {
      setMoreFailed(true);
    } finally {
      setReading(false);
    }
  }

  return <>
    {!isBound(state) ? <div className="flex min-h-[300px] flex-col items-center justify-center gap-1.5 px-4 text-center" data-testid="mailbox-unbound">
      <h3 className="text-[17px] leading-[22px] font-semibold wrap-anywhere">{isPending(state) ? state.address : "给助理一个邮箱"}</h3>
      <p className="max-w-[320px] text-[15px] leading-5 text-[#676c6c] dark:text-[#adadad]">{isPending(state) ? state.description : "把邮件发给助理，它会阅读并整理结果，回信前先问你。"}</p>
      <div className="mt-4 flex w-full max-w-[340px] justify-center gap-2.5">
      {!isPending(state) && <button type="button" className={cn(sheetCancel, "min-w-0 flex-1 bg-black/6 px-3 dark:bg-white/10")} onClick={() => setOpen("bind")}>绑定已有邮箱</button>}
      <button type="button" className={cn(sheetAction, "min-w-0 flex-1 px-3")} onClick={() => setOpen("signup")}>{state.errorCode === "signup_unknown" ? "查看" : isPending(state) ? "继续开通" : "开通新邮箱"}</button>
      </div>
    </div> : <div className="flex flex-col gap-4">
      <div className="flex items-center justify-between">
        <h3 className="text-[17px] leading-[22px] font-semibold">收件箱</h3>
        <button type="button" aria-label="邮箱设置" onClick={() => setOpen("settings")} data-testid="mailbox-settings"
          className="-me-3 grid size-11 place-items-center rounded-full focus-visible:outline-2 focus-visible:outline-sky-700"><Glyph name="gear" size={22} /></button>
      </div>
      {(state.state !== "connected" || state.verificationNote) && <p className={cn(note, "-mt-3", state.state === "error" && danger)}>{state.state !== "connected" ? state.description : state.verificationNote}</p>}
      {items.length ? <section aria-label="收件箱" className="flex flex-col gap-6">
        {items.map((item) => <button key={item.id} type="button" onClick={() => setThread(item.id)} data-testid={`mailbox-thread-${item.id}`}
          className="flex min-w-0 flex-col gap-0.5 rounded-lg text-start focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-sky-700">
          <span className="flex w-full items-center gap-1">
            {item.outgoing && <Glyph name="arrow.out" size={20} className="shrink-0" />}
            <span className="min-w-0 flex-1 truncate text-[17px] leading-[22px] font-semibold">{item.outgoing && <span className="sr-only">已回信 </span>}{item.counterpart}</span>
            <time dateTime={item.receivedAt} className="shrink-0 ps-2 text-[15px] leading-5 text-[#8a8f8f] dark:text-[#8e8e93]">{mailDay(item.receivedAt)}</time>
          </span>
          <span className="line-clamp-1 text-[15px] leading-5 wrap-anywhere">{subjectText(item.subject)}</span>
          {item.snippet && <span className="mt-1 line-clamp-2 text-[15px] leading-[19px] wrap-anywhere text-[#676c6c] dark:text-[#adadad]">{item.snippet}</span>}
          {item.status !== "done" && <span className={cn("mt-1 line-clamp-2 text-[13px] leading-[18px]", item.status === "waiting_approval" ? "text-[#0264d4] dark:text-[#1493ff]" : item.status === "failed" ? danger : "text-[#676c6c] dark:text-[#adadad]")}>{joined(mailStatus(item.status), item.reason)}</span>}
        </button>)}
        {threads.nextCursor && <Button type="button" variant="quiet" disabled={reading} onClick={() => void loadMore(threads.nextCursor!)}>
          {reading ? "正在加载…" : moreFailed ? "加载失败，重试" : "加载更早的邮件"}
        </Button>}
      </section> : <div className="flex min-h-[220px] flex-col items-center justify-center gap-1 text-center">
        <p className="text-[15px] leading-5 font-semibold">还没有邮件</p>
        <p className={cn(note, "wrap-anywhere")}>发送一封邮件到 {state.address} 试试</p>
      </div>}
    </div>}
    {open === "signup" && <SignUpMailbox state={state} close={() => setOpen(undefined)} changed={changed} />}
    {open === "bind" && <BindMailbox providers={state.providers.filter((item) => !item.signup)} close={() => setOpen(undefined)} bound={changed} />}
    {open === "settings" && isBound(state) && <MailboxSettings avatar={avatar} state={state} close={() => setOpen(undefined)} changed={changed} />}
    {thread && <MailThread id={thread} version={data} close={() => setThread(undefined)} changed={() => void refresh()} />}
  </>;
}

/** 从聊天里的卡片打开一组往来，此时面板没有在收事件。 */
export function MailThreadReference({ id, close }: { id: string; close: () => void }) {
  const { data, refresh } = usePanelRecords<MailboxRecords>("mailbox", mailEvents, readMailbox);
  return <MailThread id={id} version={data} close={close} changed={() => void refresh()} />;
}

function MailThread({ id, version, close, changed }: { id: string; version?: MailboxRecords; close: () => void; changed: () => void }) {
  const [thread, setThread] = useState<MailboxThread>();
  const [readError, setReadError] = useState("");
  const [actionError, setActionError] = useState("");
  const [busy, setBusy] = useState("");
  const [round, setRound] = useState(0);

  useEffect(() => {
    const request = new AbortController();
    api.mailThread(id, request.signal).then((next) => { setThread(next); setReadError(""); }, (failure: unknown) => {
      if (request.signal.aborted) return;
      if (failure instanceof APIError && failure.status === 404) setThread(undefined);
      setReadError(failure instanceof APIError && failure.status === 404 ? "这组邮件已不可用。" : "暂时无法读取邮件。");
    });
    return () => request.abort();
  }, [id, version, round]);

  async function act(key: string, work: () => Promise<unknown>) {
    if (busy) return;
    setBusy(key);
    setActionError("");
    try {
      await work();
    } catch (failure) {
      setActionError(errorMessage(failure));
    } finally {
      setBusy("");
      setRound((value) => value + 1);
      changed();
    }
  }

  return <FormSheet title="邮件往来" description="查看邮件、处理结果和待确认的回信" close={close} rest={0.62} wide="max-h-[82dvh] max-w-[640px] overflow-y-auto bg-[#f4f4f6] dark:bg-[#1a1a1a]" data-testid="mail-thread">
    <div className="flex flex-col gap-3.5">
      {thread && <h3 className="text-[20px] leading-6 font-semibold wrap-anywhere">{subjectText(thread.messages?.[0]?.subject ?? "")}</h3>}
      {actionError && <Failure message={actionError} />}
      {!thread && (readError ? <div className="flex flex-col items-center gap-2 py-20 text-center"><p>{readError}</p>
        <Button type="button" variant="quiet" onClick={() => setRound((value) => value + 1)}>重试</Button></div> : <Loading label="正在读取邮件" />)}
      {thread?.messages?.map((message) => <div key={message.id} className="contents">
        <MailCard message={message} busy={busy} retry={() => void act(message.id, () => api.retryMail(id, message.id))} />
        {thread.pendingApprovals?.filter((item) => item.messageId === message.id).map((item) => <ReplyApproval key={item.id} item={item} busy={busy}
          decide={(allow) => void act(item.id, () => api.decideMail(id, item.id, { revision: item.revision, decision: allow ? "allow_once" : "deny" }))} />)}
      </div>)}
    </div>
  </FormSheet>;
}

const sheetCard = cn(card, "border border-black/6 dark:border-white/8");

function MailCard({ message, busy, retry }: { message: MailboxMessage; busy: string; retry: () => void }) {
  const reply = message.replyStatus && message.replyStatus !== "pending" ? replyStatus(message.replyStatus) : undefined;
  return <article className={cn(sheetCard, "flex min-w-0 flex-col gap-2.5 text-[15px] leading-5")}>
    <header className="flex justify-between gap-3"><span className="truncate font-semibold">{message.from}</span><time dateTime={message.receivedAt} className={cn(note, "shrink-0")}>{mailStamp(message.receivedAt)}</time></header>
    <p className="whitespace-pre-wrap wrap-anywhere">{message.body || "（没有正文）"}</p>
    {message.attachments?.map((file, index) => <p key={index} className={cn(note, "flex items-center gap-1.5")}><Glyph name="paperclip" size={16} className="shrink-0" /><span className="wrap-anywhere">{file.name} · {file.sizeApproximate && "约 "}{fileSize(file.size)}</span></p>)}
    <div className="flex flex-col gap-1.5 border-t border-black/8 pt-2.5 dark:border-white/12">
      <p className={cn(note, "font-semibold", message.status === "failed" && danger)}>{joined(mailStatus(message.status), message.reason)}</p>
      {message.result && <p className="whitespace-pre-wrap wrap-anywhere">{message.result}</p>}
      {reply && <p className={cn(note, "mt-1 font-semibold")}>{reply}</p>}
      {reply && message.replyBody && <p className="whitespace-pre-wrap wrap-anywhere text-[#676c6c] dark:text-[#adadad]">{message.replyBody}</p>}
      {message.retryable && <button type="button" disabled={Boolean(busy)} onClick={retry} className="min-h-9 self-start font-semibold text-[#0264d4] disabled:opacity-50 dark:text-[#1493ff]">{busy === message.id ? "正在重试…" : "重新处理"}</button>}
    </div>
  </article>;
}

function ReplyApproval({ item, busy, decide }: { item: MailboxApproval; busy: string; decide: (allow: boolean) => void }) {
  return <section aria-label="待确认的回信" data-testid={`mail-approval-${item.id}`} className={cn(sheetCard, "flex min-w-0 flex-col gap-2.5 border-[#0264d4]/35 text-[15px] leading-5 dark:border-[#1493ff]/40")}>
    <h4 className="text-[17px] leading-[22px] font-semibold">要发送这封回信吗？</h4>
    <div className={cn(note, "wrap-anywhere")}>
      <p>收件人：{item.to}</p>
      <p>发件人：{item.from}</p>
      <p>主题：{subjectText(item.subject)}</p>
      <p>{mailStamp(item.expiresAt)}前有效</p>
    </div>
    <p className="whitespace-pre-wrap wrap-anywhere">{item.body}</p>
    <div className="flex gap-2.5">
      <button type="button" className={sheetCancel} disabled={Boolean(busy)} onClick={() => decide(false)}>不发送</button>
      <button type="button" className={sheetAction} disabled={Boolean(busy)} aria-busy={busy === item.id} onClick={() => decide(true)}>{busy === item.id && <Spinner />}发送</button>
    </div>
  </section>;
}


const blankServer = (port: string) => ({ host: "", port, encryption: "tls" });
type ServerDraft = ReturnType<typeof blankServer>;

function serverValue({ host, port, encryption }: ServerDraft) {
  const number = Number(port);
  return host.trim() && Number.isInteger(number) && number > 0 && number < 65_536 ? { host: host.trim(), port: number, encryption } : undefined;
}

/** 向 AgentMail 申请一个新邮箱：填邮箱名和本人邮箱，再填收到的验证码。申请中途离开，回来接着填。 */
function SignUpMailbox({ state, close, changed }: { state: MailboxState; close: () => void; changed: (state: MailboxState) => void }) {
  const [name, setName] = useState("");
  const [human, setHuman] = useState("");
  const [code, setCode] = useState("");
  const [step, setStep] = useState<"request" | "verify" | "resend" | "cancel">();
  const [error, setError] = useState("");
  const [resent, setResent] = useState(false);
  const pending = isPending(state), unknown = state.errorCode === "signup_unknown";
  const username = name.trim().toLowerCase();
  const ready = pending ? /^\d{6}$/.test(code) : /^[a-z0-9._-]{1,64}$/.test(username) && isAddress(human.trim());

  async function run(kind: NonNullable<typeof step>, work: () => Promise<void>) {
    if (step) return;
    setStep(kind);
    setError("");
    try {
      await work();
    } catch (failure) {
      setError(errorMessage(failure));
      // 结果不明时申请可能已经留下，以服务端的状态为准。
      await api.mailbox().then(changed, () => undefined);
    } finally {
      setStep(undefined);
    }
  }
  const submit = () => pending
    ? run("verify", async () => { changed(await api.verifyMailbox(code)); close(); })
    : run("request", async () => changed(await api.signUpMailbox({ username, humanEmail: human.trim() })));

  return <FormSheet title="开通邮箱" description={pending ? state.address : "由 AgentMail 提供"} note close={close} locked={Boolean(step)} wide="max-h-[88dvh] overflow-y-auto"
    submit={(event) => { event.preventDefault(); if (ready && !unknown) void submit(); }}
    action={unknown ? undefined : { label: step === "request" ? "正在申请…" : step === "verify" ? "正在验证…" : pending ? "完成开通" : "获取验证码", disabled: !ready || Boolean(step), testID: "mailbox-signup-submit" }} data-testid="mailbox-signup">
    {!pending ? <>
      <Field><FieldLabel htmlFor="mailbox-signup-name">邮箱名</FieldLabel>
        <div className="flex items-center gap-2">
          <Input id="mailbox-signup-name" autoComplete="off" autoCapitalize="none" spellCheck={false} placeholder="英文、数字" value={name} disabled={Boolean(step)} onChange={(event) => setName(event.target.value)} />
          <span className="shrink-0 text-[15px] text-[#676c6c] dark:text-[#adadad]">@agentmail.to</span>
        </div></Field>
      <Field><FieldLabel htmlFor="mailbox-signup-human">你的邮箱</FieldLabel>
        <Input id="mailbox-signup-human" type="email" autoComplete="email" placeholder="name@example.com" value={human} disabled={Boolean(step)} onChange={(event) => setHuman(event.target.value)} />
        <FieldDescription>验证码会发到这里，助理也只处理从这个地址发来的邮件。</FieldDescription></Field>
    </> : <>
      {unknown ? <p className={note}>{state.description}</p> : <Field><FieldLabel htmlFor="mailbox-signup-code">验证码</FieldLabel>
        <Input id="mailbox-signup-code" inputMode="numeric" autoComplete="one-time-code" maxLength={6} placeholder="6 位数字" value={code} disabled={Boolean(step)} onChange={(event) => setCode(event.target.value.trim())} />
        <FieldDescription>已发到 {state.humanEmail ?? "你的邮箱"}，24 小时内有效。</FieldDescription></Field>}
      <div className="flex flex-wrap gap-2">
        {!unknown && <Button type="button" variant="quiet" disabled={Boolean(step)} onClick={() => void run("resend", async () => { await api.resendMailboxCode(); setResent(true); })}>{step === "resend" ? "正在发送…" : resent ? "已重新发送" : "重新发送"}</Button>}
        <Button type="button" variant="quiet" className={danger} disabled={Boolean(step)} onClick={() => void run("cancel", async () => { await api.cancelMailboxSignup(); setCode(""); setResent(false); changed(await api.mailbox()); })}>取消开通</Button>
      </div>
    </>}
    {error && <Failure message={error} />}
  </FormSheet>;
}

function BindMailbox({ providers, close, bound }: { providers: MailboxProvider[]; close: () => void; bound: (state: MailboxState) => void }) {
  const [providerID, setProviderID] = useState(providers[0]?.id ?? "");
  const [address, setAddress] = useState("");
  const [code, setCode] = useState("");
  const [owners, setOwners] = useState("");
  const [imap, setImap] = useState(() => blankServer("993"));
  const [smtp, setSmtp] = useState(() => blankServer("465"));
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const provider = providers.find((item) => item.id === providerID);
  const list = parseAddresses(owners);
  const problem = list.length ? ownersProblem(list, address) : "";
  const servers = provider?.custom ? { imap: serverValue(imap), smtp: serverValue(smtp) } : undefined;
  const complete = Boolean(provider && isAddress(address.trim()) && code.trim() && list.length && !problem && (!servers || (servers.imap && servers.smtp)));

  async function bind() {
    if (!complete || !provider || busy) return;
    setBusy(true);
    setError("");
    try {
      const state = await api.bindMailbox({ address: address.trim(), provider: provider.id, ...servers, ownerAddresses: list, sendApproval: "always", authorizationCode: code.trim() });
      bound(state);
      close();
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setBusy(false);
    }
  }

  return <FormSheet title="绑定邮箱" description="填写助理的邮箱和授权码" close={close} locked={busy} wide="max-h-[88dvh] overflow-y-auto"
    submit={(event) => { event.preventDefault(); void bind(); }} action={{ label: busy ? "正在登录…" : "绑定", disabled: !complete || busy, testID: "mailbox-bind-submit" }} data-testid="mailbox-bind">
    <OptionRow id="mailbox-provider" label="邮箱服务" text={provider?.name} value={providerID} disabled={busy} className={optionField}
      choose={(value) => { setProviderID(value); setError(""); }}>
      {providers.map((item) => <option key={item.id} value={item.id}>{item.name}</option>)}
    </OptionRow>
    <Field><FieldLabel htmlFor="mailbox-address">助理的邮箱地址</FieldLabel>
      <Input id="mailbox-address" type="email" autoComplete="off" placeholder="name@example.com" value={address} disabled={busy} onChange={(event) => setAddress(event.target.value)} /></Field>
    <CodeField id="mailbox-code" code={code} setCode={setCode} disabled={busy} provider={provider} />
    {provider?.custom && <>
      <ServerFields title="收信服务器（IMAP）" id="imap" value={imap} change={setImap} disabled={busy} />
      <ServerFields title="发信服务器（SMTP）" id="smtp" value={smtp} change={setSmtp} disabled={busy} />
    </>}
    <OwnersField owners={owners} setOwners={setOwners} disabled={busy} verified={provider?.senderVerification ?? false} />
    {(problem || error) && <Failure message={problem || error} />}
  </FormSheet>;
}

function CodeField({ id, code, setCode, disabled, provider }: { id: string; code: string; setCode: (code: string) => void; disabled: boolean; provider?: MailboxProvider }) {
  return <Field><FieldLabel htmlFor={id}>授权码</FieldLabel>
    <Input id={id} type="password" autoComplete="new-password" placeholder="粘贴授权码" value={code} disabled={disabled} onChange={(event) => setCode(event.target.value)} />
    {provider && <FieldDescription>{!provider.helpUrl ? provider.help : <a href={provider.helpUrl} target="_blank" rel="noreferrer" className="whitespace-nowrap text-[#0264d4] underline-offset-2 hover:underline dark:text-[#1493ff]">如何获取授权码</a>}</FieldDescription>}
  </Field>;
}

function OwnersField({ owners, setOwners, disabled, verified }: { owners: string; setOwners: (owners: string) => void; disabled: boolean; verified: boolean }) {
  return <Field><FieldLabel htmlFor="mailbox-owners">你的发信地址</FieldLabel>
    <Textarea id="mailbox-owners" rows={2} placeholder="你平时发邮件用的地址" value={owners} disabled={disabled} onChange={(event) => setOwners(event.target.value)} />
    <FieldDescription>{verified ? "助理只处理这些地址的来信，每行一个。" : "这家邮箱暂不支持核对发件人，来信只供查看。每行一个。"}</FieldDescription>
  </Field>;
}

function ServerFields({ title, id, value, change, disabled }: { title: string; id: string; value: ServerDraft; change: (value: ServerDraft) => void; disabled: boolean }) {
  return <Field><FieldLabel htmlFor={`mailbox-${id}-host`}>{title}</FieldLabel>
    <div className="flex gap-2">
      <Input id={`mailbox-${id}-host`} placeholder="mail.example.com" value={value.host} disabled={disabled} onChange={(event) => change({ ...value, host: event.target.value })} />
      <Input aria-label={`${title}端口`} inputMode="numeric" className="w-20 shrink-0" value={value.port} disabled={disabled} onChange={(event) => change({ ...value, port: event.target.value })} />
    </div>
    <OptionRow label="加密方式" text={value.encryption === "tls" ? "TLS" : "STARTTLS"} value={value.encryption} disabled={disabled} className={optionField}
      choose={(encryption) => change({ ...value, encryption })}>
      <option value="tls">TLS</option><option value="starttls">STARTTLS</option>
    </OptionRow></Field>;
}

type SettingsPage = "main" | "name" | "owners" | "add" | "code";
const pageTitles: Record<SettingsPage, string> = { main: "Sprout 邮箱", name: "编辑发件人名字", owners: "你的发信地址", add: "添加邮箱", code: "更换授权码" };
const settingsCard = "rounded-[21px] bg-white px-[18px] dark:bg-[#323232]";
const settingsRow = "flex min-h-14 w-full items-center gap-3 py-2 text-start text-[17px] leading-[22px] focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-sky-700 disabled:opacity-50";
const settingsField = "h-14 rounded-[21px] border-0 bg-white px-[18px] text-[17px] shadow-none md:text-[17px] dark:bg-[#323232]";

/** 助理邮箱的设置，与 iOS `MailboxSettingsSheet` 一致：首页，以及从首页进入的几页。 */
function MailboxSettings({ avatar, state, close, changed }: { avatar: Identity["avatar"]; state: MailboxState; close: () => void; changed: (state: MailboxState) => void }) {
  const [page, setPage] = useState<SettingsPage>("main");
  const [text, setText] = useState("");
  const [saving, setSaving] = useState("");
  const [error, setError] = useState("");
  const [removing, setRemoving] = useState<string>();
  const [unbinding, setUnbinding] = useState(false);
  const owners = state.ownerAddresses;
  const provider = state.providers?.find((item) => item.id === state.provider);
  const busy = Boolean(saving);
  const value = text.trim();
  const show = (next: SettingsPage, initial = "") => { setPage(next); setText(initial); setError(""); };

  async function save(kind: string, patch: Parameters<typeof api.updateMailbox>[0], then?: SettingsPage) {
    if (saving) return;
    setSaving(kind);
    setError("");
    try {
      changed(await api.updateMailbox(patch));
      if (then) show(then);
    } catch (failure) {
      setError(errorMessage(failure));
    } finally {
      setSaving("");
      setRemoving(undefined);
    }
  }

  async function unbind() {
    setSaving("unbind");
    setError("");
    try {
      await api.unbindMailbox();
      changed({ ...state, state: "unbound" });
      close();
    } catch (failure) {
      setError(errorMessage(failure));
      setUnbinding(false);
    } finally {
      setSaving("");
    }
  }

  function submit() {
    if (page === "name") return void save("name", { senderName: value }, "main");
    if (page === "code") return void save("code", { authorizationCode: value }, "main");
    const problem = owners.some((item) => item.toLowerCase() === value.toLowerCase()) ? "这个地址已经添加过了" : ownersProblem([value], state.address);
    if (problem) setError(problem);
    else void save("add", { ownerAddresses: [...owners, value] }, "owners");
  }

  const chevron = <Glyph name="chevron.right" size={18} className="shrink-0 opacity-40" />;
  const failure = error && <p role="alert" className={cn(danger, "px-3 text-[13px] leading-[18px]")}>{error}</p>;
  const form = (label: string, about: ReactNode, input: ReactNode, unchanged = false) => <form className="flex flex-col gap-2" onSubmit={(event) => { event.preventDefault(); if (value && !busy && !unchanged) submit(); }}>
    {input}
    <p className={cn(note, "px-3")}>{about}</p>
    {failure}
    <button type="submit" className={cn(sheetAction, "mt-6")} disabled={!value || busy || unchanged} aria-busy={busy}>{busy && <Spinner />}{label}</button>
  </form>;

  return <FormSheet title={pageTitles[page]} description="管理助理的邮箱" close={close} back={page === "main" ? undefined : () => show(page === "add" ? "owners" : "main")} locked={saving === "unbind"} rest={0.94}
    wide="max-h-[88dvh] overflow-y-auto" grouped data-testid="mailbox-settings-sheet">
    {page === "main" && <div className="flex flex-col gap-4">
      <div className={cn(settingsCard, "flex min-h-[92px] items-center gap-4 ps-3")}>
        <span className="size-11 shrink-0 overflow-hidden rounded-full"><AvatarPortrait avatar={avatar} still className="size-full" /></span>
        <span className="min-w-0 flex-1"><span className="block truncate text-[17px] leading-[22px]">{state.address}</span><span className={cn(note, "block truncate")}>{state.senderName}</span></span>
        <button type="button" disabled={busy} onClick={() => show("name", state.senderName)} className="min-h-11 shrink-0 text-[17px] text-[#0264d4] focus-visible:outline-2 focus-visible:outline-sky-700 dark:text-[#1493ff]">编辑</button>
      </div>
      {(state.state === "error" || state.state === "connecting") && <p className={cn(note, "px-3", state.state === "error" && danger)}>{state.description}</p>}
      <div className="flex flex-col gap-2">
        <button type="button" className={cn(settingsCard, settingsRow)} onClick={() => show("owners")}><span className="flex-1">你的发信地址</span>{chevron}</button>
        <p className={cn(note, "px-3")}>{state.senderVerification ? "请使用只有你能访问的邮箱。能使用这个邮箱的人，都可以通过邮件让助理做事。" : state.verificationNote}</p>
      </div>
      <div className={cn(settingsCard, settingsRow)}>
        <span className="flex-1">接收新邮件<span className={cn(note, "block")}>{state.delivery === "poll" ? "每分钟检查一次，回信前先问你。" : "收到后立即处理，回信前先问你。"}</span></span>
        <Switch label="接收新邮件" checked={state.state !== "paused"} disabled={busy} change={(on) => void save("paused", { paused: !on })} />
      </div>
      {!provider?.signup && <button type="button" className={cn(settingsCard, settingsRow)} onClick={() => show("code")}><span className="flex-1">更换授权码</span>{chevron}</button>}
      {failure}
      <button type="button" className={cn(settingsCard, settingsRow, danger)} disabled={busy} onClick={() => setUnbinding(true)}>解绑邮箱</button>
    </div>}
    {page === "owners" && <div className="flex flex-col gap-6">
      <div className={cn(settingsCard, "py-3.5 text-[15px] leading-5")}><p className="font-semibold">运作方式</p>
        <p>{state.senderVerification ? "来自这些地址的邮件，助理收到后直接处理，回信前会先问你。请使用只有你能访问的邮箱。" : "这家邮箱暂不支持核对发件人，来信只供查看。"}</p></div>
      <section aria-label="你的邮箱" className="flex flex-col gap-2">
        <h3 className="px-3 text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">你的邮箱</h3>
        <div className={cn(settingsCard, "divide-y divide-black/10 dark:divide-white/12")}>
          {owners.map((item) => <div key={item} className="flex min-h-14 items-center gap-2"><span className="min-w-0 flex-1 truncate text-[17px]">{item}</span>
            <button type="button" aria-label={`移除 ${item}`} disabled={busy} onClick={() => setRemoving(item)} className="-me-3 grid size-11 shrink-0 place-items-center rounded-full text-[#676c6c] focus-visible:outline-2 focus-visible:outline-sky-700 dark:text-[#adadad]"><CircleMinus aria-hidden="true" className="size-5" strokeWidth={1.7} /></button></div>)}
          <button type="button" className={settingsRow} disabled={busy || owners.length >= 50} onClick={() => show("add")}><Glyph name="plus" size={22} />添加邮箱</button>
        </div>
      </section>
      {failure}
    </div>}
    {page === "name" && form("保存", "收件人会看到这个名字和助理的邮箱地址。以后可以随时修改。",
      <Input aria-label="发件人名字" autoFocus maxLength={64} value={text} disabled={busy} onChange={(event) => setText(event.target.value)} className={settingsField} />, value === state.senderName)}
    {page === "add" && form("添加", "助理会直接处理从这个地址发来的邮件。",
      <Input aria-label="你的邮箱" type="email" autoFocus autoCapitalize="none" placeholder="你的邮箱" value={text} disabled={busy} onChange={(event) => { setText(event.target.value); setError(""); }} className={settingsField} />)}
    {page === "code" && form("验证并保存", provider?.helpUrl ? <a href={provider.helpUrl} target="_blank" rel="noreferrer" className="text-[#0264d4] dark:text-[#1493ff]">如何获取授权码</a> : provider?.help,
      <Input aria-label="授权码" type="password" autoComplete="new-password" autoFocus placeholder="粘贴授权码" value={text} disabled={busy} onChange={(event) => setText(event.target.value)} className={settingsField} />)}
    {removing && <ConfirmSheet title="移除邮箱？" message={`助理将不再处理来自 ${removing} 的邮件。`} action="移除" pending={busy} close={() => setRemoving(undefined)}
      confirm={() => void save("owners", { ownerAddresses: owners.filter((item) => item !== removing) })} testID="mailbox-owner-remove-confirm" />}
    {unbinding && <ConfirmSheet title="解绑邮箱？" message={unbindMessage(state, provider)} action="解绑"
      pending={saving === "unbind"} close={() => setUnbinding(false)} confirm={() => void unbind()} testID="mailbox-unbind-confirm" />}
  </FormSheet>;
}

const unbindMessage = (state: MailboxState, provider?: MailboxProvider) =>
  `Sprout 会删除 ${state.address} 的登录信息和收件箱记录，不再收信。${provider?.signup ? "AgentMail 上的邮箱仍会保留。" : "邮箱里的邮件不受影响。"}`;
