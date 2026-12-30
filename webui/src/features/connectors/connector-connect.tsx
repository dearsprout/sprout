import { List, LockKeyhole, SlidersHorizontal } from "@/components/ui/icons";
import type { LucideIcon } from "lucide-react";
import { useCallback, useState } from "react";
import { api } from "@/client/api";
import type { Connector } from "@/client/api";
import { BottomSheet, Spinner, sheetAction, sheetCancel } from "@/components/ui/bottom-sheet";
import { ConnectorMark } from "./connector-mark";
import { useConnectorOAuth } from "./connector-oauth";
import { CredentialForm, SignInForm } from "./credential-form";

export const isConnected = (connector: Connector) => connector.state === "connected" && !connector.needsReauth;
/** Connected inside Sprout, without an account whose authorization could be looked at. */
export const connectsInApp = (connector: Connector) => Boolean(connector.connection) && connector.connection.type !== "oauth";

/**
 * Can be connected from the connection card (iOS `offersConnection`). The phone's own calendar, reminders and maps
 * need the iPhone app; an authorized account that expired is authorized again in the details.
 */
export function offersConnection(connector: Connector) {
  if (!connector.available && !connector.needsReauth || connector.state === "coming_soon" || connector.connection?.type === "device") return false;
  return connectsInApp(connector) ? !isConnected(connector)
    : connector.state === "disconnected" && connector.allowedActions.includes("connect");
}

/**
 * iOS `ConnectorConnectSheet`, shared by the connector pages and the chat card: first what the connector can do, which
 * actions ask and how data is used, then the authorization page, the connection details or the sign-in.
 * `close(true)` reports a finished connection.
 */
export function ConnectSheet({ connector: initial, assistant = "Sprout", close }: {
  connector: Connector; assistant?: string; close: (connected: boolean) => void;
}) {
  const [connector, setConnector] = useState(initial);
  const [filling, setFilling] = useState(false);
  const [verifying, setVerifying] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [failure, setFailure] = useState<string>();
  const { id } = initial;

  // The connection details may be followed by a sign-in, so the card stays until the connector says it is connected.
  const update = useCallback(async (returned = false) => {
    setConfirming(true);
    try {
      const latest = await api.connector(id);
      if (latest.id !== id) throw new Error();
      if (isConnected(latest)) close(true);
      else {
        setConnector(latest);
        if (returned) setFailure("授权还没有完成，可以重新连接。");
      }
    } catch {
      setFailure("暂时无法确认连接结果，请重试。");
    } finally {
      setConfirming(false);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `close` is fixed for one card; a new `update` would cancel the authorization.
  }, [id]);
  const authorized = useCallback(() => void update(true), [update]);
  const refresh = useCallback(() => void update(), [update]);
  const oauth = useConnectorOAuth(authorized, setFailure);
  const { connection } = connector;
  const busy = confirming || oauth.opening !== undefined;

  function proceed() {
    if (busy) return;
    setFailure(undefined);
    if (connectsInApp(connector)) setFilling(true);
    else void oauth.open("connect", (signal) => api.connectorConnectInfo(id, signal));
  }

  const cancel = <button type="button" className={sheetCancel} disabled={verifying || confirming} data-testid="connector-connect-cancel" onClick={() => close(false)}>取消</button>;
  const title = filling ? `连接${connector.name}` : connector.name;
  const notice = failure && <p role="alert" className="pb-2 text-center text-[13px] leading-[18px] text-[#c02038] dark:text-[#ff5a66]">{failure}</p>;
  return <BottomSheet title={title} description={connector.description || title} form={filling}
    locked={verifying || busy} close={() => close(false)} data-testid="connector-connect-sheet">
    <div className="flex flex-col items-center gap-1.5 text-center">
      <span className="mb-2"><ConnectorMark connector={connector} size={56} /></span>
      <h2 aria-hidden="true" className="text-[22px] leading-7 font-bold wrap-anywhere">{title}</h2>
      {connector.description && <p aria-hidden="true" className="text-[#676c6c] wrap-anywhere dark:text-[#adadad]">{connector.description}</p>}
    </div>
    {filling ? <div className="mt-[18px] flex flex-col gap-1">
      {connection.type === "credential" && <CredentialForm key="credential" id={id} connection={connection} disabled={confirming} refresh={refresh} onPending={setVerifying} />}
      {connection.type === "sign_in" && <SignInForm key="sign_in" id={id} name={connector.name} connection={connection} refresh={refresh} />}
      {notice}
      {cancel}
    </div> : <>
      <ul className="mt-[22px] flex flex-col gap-4">
        {connector.methods.length > 0 && <Point icon={List} title={`${assistant} 可以帮你`}>{connector.methods.map(({ name }) => name).join("；")}。</Point>}
        <Point icon={SlidersHorizontal} title="由你决定哪些操作先问你">需要确认的操作会先问你。连接后可以逐项修改，也可以随时断开。</Point>
        <Point icon={LockKeyhole} title="数据怎么使用">登录或连接信息只保存在运行 Sprout 的电脑上。处理请求时，相关内容会发送给你配置的模型服务。</Point>
      </ul>
      <div className="mt-[22px] flex flex-col gap-1">
        {notice}
        <button type="button" className={sheetAction} aria-busy={busy} data-testid="connector-connect-continue" onClick={proceed}>
          {busy ? <><Spinner /><span className="sr-only">正在连接</span></> : connectsInApp(connector) ? "继续" : "连接"}
        </button>
        {cancel}
      </div>
    </>}
  </BottomSheet>;
}

function Point({ icon: Icon, title, children }: { icon: LucideIcon; title: string; children: React.ReactNode }) {
  return <li className="flex gap-3.5">
    <Icon aria-hidden="true" className="mx-0.5 mt-px size-[22px] shrink-0" strokeWidth={1.65} />
    <span className="flex min-w-0 flex-1 flex-col gap-[3px]">
      <span className="font-semibold">{title}</span>
      <span className="text-[13px] leading-[18px] text-[#676c6c] wrap-anywhere dark:text-[#adadad]">{children}</span>
    </span>
  </li>;
}
