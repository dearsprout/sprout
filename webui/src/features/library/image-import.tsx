import { Camera, ImagePlus } from "@/components/ui/icons";
import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api, newRequestID } from "@/client/api";
import type { ImageCapability, VideoImportInput } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { FormSheet } from "@/components/ui/form-sheet";
import { Textarea } from "@/components/ui/textarea";
import { term } from "@/lib/skin-theme";

export function ImageImport({ sessionID, attachToChat = false, camera = false, onImported, initialFile }: {
  sessionID?: string; attachToChat?: boolean; camera?: boolean; onImported: () => void;
  /** A file already chosen in the system panel (desktop 「+」): only the confirmation sheet shows. */
  initialFile?: File;
}) {
  const [capability, setCapability] = useState<ImageCapability>();
  const [loaded, setLoaded] = useState(false);
  const [readError, setReadError] = useState("");
  const [reload, setReload] = useState(0);
  useEffect(() => {
    if (!sessionID) return;
    const controller = new AbortController();
    setLoaded(false);
    setCapability(undefined);
    setReadError("");
    void api.artifactCapabilities(controller.signal).then(({ image }) => {
      if (!controller.signal.aborted) setCapability(image);
    }).catch((failure: unknown) => {
      if (!controller.signal.aborted) setReadError(errorMessage(failure));
    }).finally(() => { if (!controller.signal.aborted) setLoaded(true); });
    return () => controller.abort();
  }, [sessionID, reload]);
  if (!sessionID) return <p className="text-sm text-muted-foreground">打开会话后可添加图片。</p>;
  if (!loaded) return <Loading />;
  if (readError) return <div><Failure message={readError} /><Button variant="quiet" onClick={() => setReload((value) => value + 1)}>重试读取图片能力</Button></div>;
  const maxBytes = capability?.maxBytes;
  if (!capability?.importAvailable || !maxBytes || !Number.isSafeInteger(maxBytes) || maxBytes <= 0
      || !capability.mediaTypes?.some((type) => ["image/png", "image/jpeg"].includes(type))) {
    return <p className="text-sm text-muted-foreground">当前服务未提供图片导入。</p>;
  }
  return <ImageImportControl key={sessionID} sessionID={sessionID} maxBytes={maxBytes} attachToChat={attachToChat} camera={camera} onImported={onImported} initialFile={initialFile} />;
}

function ImageImportControl({ sessionID, maxBytes, attachToChat, camera, onImported, initialFile }: {
  sessionID: string; maxBytes: number; attachToChat: boolean; camera: boolean; onImported: () => void; initialFile?: File;
}) {
  const [file, setFile] = useState<File>();
  const [preview, setPreview] = useState<string>();
  const [caption, setCaption] = useState("");
  const [attempt, setAttempt] = useState<Omit<VideoImportInput, "thumbnail">>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const picker = useRef<HTMLInputElement>(null);
  const cameraPicker = useRef<HTMLInputElement>(null);
  const lifetime = useRef<AbortController>(null);
  const saving = useRef(false);
  const captionID = useId();
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => controller.abort();
  }, []);
  useEffect(() => {
    if (!file) { setPreview(undefined); return; }
    const url = URL.createObjectURL(file);
    setPreview(url);
    return () => URL.revokeObjectURL(url);
  }, [file]);
  function select(next?: File) {
    if (!next || saving.current) return;
    setError("");
    if (!next.size || next.size > maxBytes || !["image/png", "image/jpeg"].includes(next.type)) {
      setError(`请选择 PNG 或 JPEG 图片，大小不超过 ${Math.round(maxBytes / 1024 / 1024)} MiB。`);
      return;
    }
    setFile(next); setAttempt(undefined); setCaption("");
  }
  function clear() { setFile(undefined); setAttempt(undefined); setCaption(""); setError(""); }
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => { if (initialFile) select(initialFile); }, [initialFile]);
  async function save(event: FormEvent) {
    event.preventDefault();
    const signal = lifetime.current?.signal;
    if (!file || saving.current || !signal || signal.aborted) return;
    if (new TextEncoder().encode(caption).length > 4096) { setError("图片说明不能超过 4096 字节。"); return; }
    const request = attempt ?? { requestId: newRequestID(), file, attachToChat, caption };
    setAttempt(request); saving.current = true; setBusy(true); setError("");
    try {
      const result = await api.importImage(sessionID, request, signal);
      if (signal.aborted) return;
      if (result.artifact.status === "deleted") { setError("这次导入的原图片已删除。"); return; }
      clear(); onImported();
    } catch (failure) { if (!signal.aborted) setError(errorMessage(failure)); }
    finally { saving.current = false; if (!signal.aborted) setBusy(false); }
  }
  return <div className="flex flex-col items-start gap-2">
    {!file && error && <Failure message={error} />}
    <div className={initialFile ? "hidden" : "flex flex-wrap gap-2"}>
      <Button variant="outline" onClick={() => picker.current?.click()}><ImagePlus aria-hidden="true" />{attachToChat ? "选择照片" : "导入图片"}</Button>
      {camera && <Button variant="outline" onClick={() => cameraPicker.current?.click()}><Camera aria-hidden="true" />拍照</Button>}
    </div>
    <input ref={picker} type="file" accept="image/png,image/jpeg" className="hidden" onChange={(event) => { select(event.currentTarget.files?.[0]); event.currentTarget.value = ""; }} />
    {camera && <input ref={cameraPicker} type="file" accept="image/png,image/jpeg" capture="environment" className="hidden" onChange={(event) => { select(event.currentTarget.files?.[0]); event.currentTarget.value = ""; }} />}
    {file && <FormSheet title={attachToChat ? "添加图片到聊天" : "导入图片"} note close={clear} locked={busy} submit={(event) => void save(event)} wide="max-h-[85dvh] overflow-y-auto"
      description={attachToChat ? "图片会作为一条附件消息保存。需要助理处理时，可另发一条消息。" : `图片保存在当前会话的${term.library}。`}
      action={{ label: busy ? "正在导入…" : attempt ? "重试" : "导入", disabled: busy }}>
      {preview && <img src={preview} alt={file.name} className="max-h-60 self-center rounded-xl object-contain" />}
      {attachToChat && <><label htmlFor={captionID} className="text-sm font-medium">图片说明（可选）</label>
        <Textarea id={captionID} rows={2} value={caption} maxLength={4096} disabled={busy || Boolean(attempt)} onChange={(event) => setCaption(event.target.value)} /></>}
      {error && <Failure message={error} />}
    </FormSheet>}
  </div>;
}
