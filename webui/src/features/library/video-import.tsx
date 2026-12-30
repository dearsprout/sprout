import { Upload } from "@/components/ui/icons";
import { useEffect, useId, useRef, useState } from "react";
import type { FormEvent } from "react";
import { Failure, Loading } from "@/components/ui/feedback";
import { api, newRequestID } from "@/client/api";
import type { VideoCapability, VideoImportInput } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { FormSheet } from "@/components/ui/form-sheet";
import { Field, FieldDescription, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { term } from "@/lib/skin-theme";

export function useVideoCapability(enabled: boolean) {
  const [result, setResult] = useState<{ capability?: VideoCapability; error?: string }>();
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    void api.artifactCapabilities(controller.signal).then(({ video }) => {
      if (controller.signal.aborted) return;
      const allowed = video?.importAvailable && video.mediaTypes?.includes("video/mp4") && Number.isSafeInteger(video.maxBytes) && video.maxBytes > 0;
      setResult({ capability: allowed ? video : undefined });
    }).catch((failure: unknown) => {
      if (!controller.signal.aborted) setResult({ error: errorMessage(failure) });
    });
    return () => controller.abort();
  }, [enabled, revision]);
  return { ...result, loading: enabled && !result, reload() { setResult(undefined); setRevision((value) => value + 1); } };
}

export function ChatVideoImport({ sessionID, onImported, initialFile }: { sessionID?: string; onImported: () => void; initialFile?: File }) {
  const video = useVideoCapability(Boolean(sessionID));
  if (!sessionID) return <p className="text-sm text-stone-600 dark:text-[#adadad]">打开会话后可添加视频。</p>;
  if (video.loading) return <Loading />;
  if (video.error) return <div className="flex flex-wrap items-start gap-2"><Failure message={video.error} />
    <Button type="button" variant="outline" onClick={video.reload}>重试读取视频能力</Button></div>;
  if (!video.capability) return <p className="text-sm text-stone-600 dark:text-[#adadad]">当前服务未提供视频导入。</p>;
  return <VideoImportControl key={sessionID} sessionID={sessionID} capability={video.capability} attachToChat onImported={onImported} initialFile={initialFile} />;
}

export function VideoImportControl({ sessionID, capability, attachToChat, onImported, initialFile }: {
  sessionID: string;
  capability: VideoCapability;
  attachToChat: boolean;
  onImported: () => void;
  /** A file already chosen in the system panel (desktop 「+」): the form opens with it. */
  initialFile?: File;
}) {
  const fields = useId();
  const [open, setOpen] = useState(Boolean(initialFile));
  const [file, setFile] = useState<File | undefined>(initialFile);
  const [thumbnail, setThumbnail] = useState<File>();
  const [caption, setCaption] = useState("");
  const [attempt, setAttempt] = useState<VideoImportInput>();
  const [inputVersion, setInputVersion] = useState(0);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const saving = useRef(false);
  const lifetime = useRef<AbortController>(null);
  useEffect(() => {
    const controller = new AbortController();
    lifetime.current = controller;
    return () => controller.abort();
  }, []);
  const formLabel = attachToChat ? "添加视频到聊天" : `导入到${term.library}`;

  function clearSelection() {
    setFile(undefined);
    setThumbnail(undefined);
    setCaption("");
    setError("");
    setAttempt(undefined);
    setInputVersion((value) => value + 1);
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    const signal = lifetime.current?.signal;
    if (!file || saving.current || !signal || signal.aborted) return;
    if (!/\.mp4$/i.test(file.name) || file.size === 0 || file.size > capability.maxBytes) {
      setError("请选择符合大小限制的 MP4 文件。");
      return;
    }
    if (thumbnail && (!/\.png$/i.test(thumbnail.name) || thumbnail.size === 0 || thumbnail.size > 1024 * 1024)) {
      setError("封面需要是有效的 PNG，大小不超过 1 MiB。");
      return;
    }
    if (new TextEncoder().encode(caption).length > 4096) {
      setError("视频说明不能超过 4096 字节。");
      return;
    }
    const request = attempt ?? { requestId: newRequestID(), file, thumbnail, attachToChat, caption };
    setAttempt(request);
    saving.current = true;
    setBusy(true);
    setError("");
    try {
      const result = await api.importVideo(sessionID, request, signal);
      if (signal.aborted) return;
      if (result.artifact.status === "deleted") {
        setError("这次导入的原文件已删除。");
        return;
      }
      clearSelection();
      setOpen(false);
      onImported();
    } catch (failure) {
      if (!signal.aborted) setError(errorMessage(failure));
    } finally {
      saving.current = false;
      if (!signal.aborted) setBusy(false);
    }
  }

  return <div className="flex min-w-0 flex-col items-start gap-2">
    {error && !open && <Failure message={error} />}
    {!initialFile && <Button type="button" variant="outline" onClick={() => setOpen(true)}>
      <Upload aria-hidden="true" data-icon="inline-start" />{attachToChat ? "选择 MP4 视频" : "导入视频"}
    </Button>}
    {open && <FormSheet title={formLabel} note close={() => setOpen(false)} locked={busy} submit={(event) => void save(event)} wide="max-h-[85dvh] overflow-y-auto"
      description={attachToChat ? "添加后显示为一条带视频的消息。需要助理处理时，可另发一条消息。" : "视频仅加入当前会话的媒体。"}
      action={{ label: busy ? "正在导入…" : attempt ? "重试" : "导入", disabled: !file || busy }}>
      <FieldGroup>
        <Field>
          <FieldLabel htmlFor={fields + "-mp4"}>MP4 文件</FieldLabel>
          <Input key={"mp4-" + inputVersion} id={fields + "-mp4"} type="file" accept="video/mp4,.mp4"
            disabled={busy || Boolean(attempt)} onChange={(event) => { setFile(event.target.files?.[0]); setError(""); }} />
          <FieldDescription>{file?.name || `文件最大 ${(capability.maxBytes / (1024 * 1024)).toLocaleString("zh-CN")} MiB`}</FieldDescription>
        </Field>
        <Field>
          <FieldLabel htmlFor={fields + "-thumbnail"}>PNG 封面（可选）</FieldLabel>
          <Input key={"png-" + inputVersion} id={fields + "-thumbnail"} type="file" accept="image/png,.png"
            disabled={busy || Boolean(attempt)} onChange={(event) => { setThumbnail(event.target.files?.[0]); setError(""); }} />
          <FieldDescription>{thumbnail?.name || "长边不超过 720 像素，大小不超过 1 MiB"}</FieldDescription>
        </Field>
        {attachToChat && <Field>
          <FieldLabel htmlFor={fields + "-caption"}>视频说明（可选）</FieldLabel>
          <Textarea id={fields + "-caption"} rows={2} maxLength={4096} value={caption} disabled={busy || Boolean(attempt)}
            onChange={(event) => { setCaption(event.target.value); setError(""); }} />
        </Field>}
      </FieldGroup>
      {error && <Failure message={error} />}
      {attempt && !busy && <Button type="button" variant="ghost" className="self-start" onClick={clearSelection}>放弃此请求并重新选择</Button>}
    </FormSheet>}
  </div>;
}
