import { useState } from "react";
import type { FormEvent } from "react";
import { Failure } from "@/components/ui/feedback";
import { api } from "@/client/api";
import type { Identity, IdentityFields } from "@/client/api";
import { errorMessage } from "@/client/format";
import { Button } from "@/components/ui/button";
import { Field, FieldGroup, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { cn } from "@/lib/utils";
import { allowedAvatarImages, avatarFileError, useAvatarPreview, validAvatarFile } from "./avatar-file";
import { AvatarPortrait, contrastingText, validColor } from "./portrait";
import type { UpdateIdentity } from "./use-identity";

const optionalFields = [
  { id: "character", label: "角色", max: 120 },
  { id: "vibe", label: "交流风格", max: 120 },
  { id: "emoji", label: "表情", max: 16 },
  { id: "tagline", label: "一句话介绍", max: 160 },
] as const;

const descriptionLimit = 1000;

export function AppearanceForm({ identity, update, avatarOnly = false, personaOnly = false, onSaved }: {
  identity: Identity;
  update: UpdateIdentity;
  avatarOnly?: boolean;
  personaOnly?: boolean;
  onSaved?: () => void;
}) {
  const [fields, setFields] = useState<Partial<IdentityFields>>({});
  const [image, setImage] = useState<File>();
  const [dark, setDark] = useState<File>();
  const [removeImage, setRemoveImage] = useState(false);
  const [removeDark, setRemoveDark] = useState(false);
  const [color, setColor] = useState<string>();
  const [inputRevision, setInputRevision] = useState(0);
  const [pending, setPending] = useState(false);
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const lightPreview = useAvatarPreview(image);
  const darkPreview = useAvatarPreview(dark);
  const previewAvatar = {
    ...identity.avatar,
    image: removeImage ? undefined : identity.avatar.image,
    darkmodeImage: removeImage || removeDark ? undefined : identity.avatar.darkmodeImage,
  };
  const previewColor = validColor(color ?? identity.avatar.chatThemeColorOverride) ??
    validColor(identity.avatar.chatThemeColor) ?? "#e2d3d0";

  function field(key: keyof IdentityFields, value: string) {
    setFields((draft) => ({ ...draft, [key]: value }));
    setNotice("");
  }

  function choose(file: File | undefined, darkMode: boolean) {
    if (file && !validAvatarFile(file)) {
      setError(avatarFileError);
      setInputRevision((value) => value + 1);
      return;
    }
    setError("");
    setNotice("");
    if (darkMode) {
      setDark(file);
      setRemoveDark(false);
      if (file) setRemoveImage(false);
    } else {
      setImage(file);
      if (file) setRemoveImage(false);
    }
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    if (pending) return;
    const changes: Partial<IdentityFields> = {};
    for (const [key, text] of Object.entries(fields) as [keyof IdentityFields, string][]) {
      if ((identity[key] ?? "") !== text.trim()) changes[key] = text.trim();
    }
    if (changes.name !== undefined && (!changes.name || Array.from(changes.name).length > 60)) {
      setError("昵称不能为空，最多 60 个字符。");
      return;
    }
    for (const { id, label, max } of optionalFields) {
      if (Array.from(changes[id] ?? "").length > max) {
        setError(`${label}最多 ${max} 个字符。`);
        return;
      }
    }
    if (Array.from(changes.description ?? "").length > descriptionLimit) {
      setError(`描述最多 ${descriptionLimit} 个字符。`);
      return;
    }
    if (color && !validColor(color)) {
      setError("聊天颜色请输入 #RRGGBB 格式。");
      return;
    }
    const changedColor = color !== undefined && color !== (identity.avatar.chatThemeColorOverride ?? "");
    const uploads = new FormData();
    if (image) uploads.set("image", image);
    if (dark) uploads.set("darkmodeImage", dark);
    if (removeImage) uploads.set("removeImage", "true");
    if (removeDark) uploads.set("removeDarkmodeImage", "true");
    if (changedColor) uploads.set("chatThemeColorOverride", color);
    const changeText = Object.keys(changes).length > 0;
    const changeAvatar = image || dark || removeImage || removeDark || changedColor;
    if (!changeText && !changeAvatar) {
      setNotice("当前设置没有变化。");
      return;
    }
    setNotice("");
    setError("");
    setPending(true);
    let savedText = false;
    try {
      if (changeText) {
        update(await api.updateIdentity(changes));
        setFields({});
        savedText = true;
      }
      if (changeAvatar) {
        update(await api.updateAvatar(uploads), "avatar");
        setImage(undefined);
        setDark(undefined);
        setRemoveImage(false);
        setRemoveDark(false);
        setColor(undefined);
        setInputRevision((value) => value + 1);
      }
      setNotice(personaOnly ? "角色设定已保存。" : "形象已保存。");
      onSaved?.();
    } catch (failure) {
      setError((savedText ? "昵称和资料已保存，形象尚未保存。 " : "") + errorMessage(failure));
    } finally {
      setPending(false);
    }
  }

  return (
    <form onSubmit={(event) => void save(event)} className="flex min-w-0 flex-col gap-4">
      {!personaOnly && <div className="flex flex-col items-center gap-2 rounded-[20px] bg-white dark:bg-[#262626] px-4 py-5">
        <div className="flex gap-5">
          <div className="flex flex-col items-center gap-1 text-[12px] text-[#676c6c] dark:text-[#adadad]">
            <AvatarPortrait avatar={previewAvatar} dark={false} preview={lightPreview} className="size-[68px]" />
            浅色
          </div>
          <div className="flex flex-col items-center gap-1 text-[12px] text-[#676c6c] dark:text-[#adadad]">
            <AvatarPortrait avatar={previewAvatar} dark preview={darkPreview || (!previewAvatar.darkmodeImage ? lightPreview : undefined)} className="size-[68px]" />
            深色
          </div>
        </div>
        <p className="max-w-full truncate text-[15px] font-semibold">{(fields.name ?? identity.name).trim() || "Sprout"}</p>
        {!avatarOnly && <span style={{ backgroundColor: previewColor }} className={cn("max-w-full rounded-[22px] px-[15px] py-2 text-[14px]", contrastingText(previewColor))}>聊天颜色预览</span>}
      </div>}
      {error && <Failure message={error} />}
      {notice && <p role="status" className="text-[14px] text-[#4d5656] dark:text-[#c6c6c6]">{notice}</p>}
      <fieldset disabled={pending} className="flex min-w-0 flex-col gap-4">
        {!avatarOnly && <FieldGroup className="gap-3 rounded-[20px] bg-white dark:bg-[#262626] p-4">
          <Field>
            <FieldLabel htmlFor="appearance-name">助理名称</FieldLabel>
            <Input id="appearance-name" value={fields.name ?? identity.name} onChange={(event) => field("name", event.target.value)} required />
          </Field>
          {optionalFields.map(({ id, label }) => (
            <Field key={id}>
              <FieldLabel htmlFor={`appearance-${id}`}>{label}</FieldLabel>
              <Input id={`appearance-${id}`} value={fields[id] ?? identity[id] ?? ""} onChange={(event) => field(id, event.target.value)} />
            </Field>
          ))}
          <Field>
            <FieldLabel htmlFor="appearance-description">角色说明</FieldLabel>
            <Textarea id="appearance-description" value={fields.description ?? identity.description ?? ""} onChange={(event) => field("description", event.target.value)} rows={2} />
          </Field>
        </FieldGroup>}
        {!personaOnly && <FieldGroup className="gap-3 rounded-[20px] bg-white dark:bg-[#262626] p-4">
          <Field>
            <FieldLabel htmlFor="appearance-image">头像</FieldLabel>
            <Input key={`image:${inputRevision}`} id="appearance-image" type="file" accept={allowedAvatarImages} onChange={(event) => choose(event.target.files?.[0], false)} className="h-auto min-h-10" />
            {image && <p className="text-[13px] wrap-anywhere text-[#676c6c] dark:text-[#adadad]">{image.name}</p>}
          </Field>
          <Field>
            <FieldLabel htmlFor="appearance-dark">深色头像</FieldLabel>
            <Input key={`dark:${inputRevision}`} id="appearance-dark" type="file" accept={allowedAvatarImages} onChange={(event) => choose(event.target.files?.[0], true)} className="h-auto min-h-10" />
            {dark && <p className="text-[13px] wrap-anywhere text-[#676c6c] dark:text-[#adadad]">{dark.name}</p>}
          </Field>
          <div className="flex flex-wrap gap-2">
            <Button type="button" variant="secondary" size="sm" aria-pressed={removeImage} onClick={() => {
              setImage(undefined);
              setDark(undefined);
              setRemoveImage(true);
              setRemoveDark(false);
              setInputRevision((value) => value + 1);
              setNotice("");
            }}>恢复默认头像</Button>
            <Button type="button" variant="secondary" size="sm" aria-pressed={removeDark} disabled={removeImage} onClick={() => {
              setDark(undefined);
              setRemoveDark(true);
              setInputRevision((value) => value + 1);
              setNotice("");
            }}>清除深色头像</Button>
          </div>
          {!avatarOnly && <Field>
            <FieldLabel htmlFor="appearance-color">聊天颜色</FieldLabel>
            <div className="flex min-w-0 items-center gap-2">
              <Input id="appearance-color" type="color" value={previewColor} className="size-10 shrink-0 px-1" onChange={(event) => setColor(event.target.value)} />
              <Input aria-label="颜色十六进制" value={color ?? identity.avatar.chatThemeColorOverride ?? ""} placeholder={previewColor}
                maxLength={7} className="min-w-0 flex-1" onChange={(event) => setColor(event.target.value)} />
              <Button type="button" variant="secondary" size="sm" aria-label="恢复默认颜色" onClick={() => setColor("")}>恢复默认</Button>
            </div>
          </Field>}
        </FieldGroup>}
        <Button type="submit" disabled={personaOnly && !Object.entries(fields).some(([key, value]) => value.trim() !== (identity[key as keyof IdentityFields] ?? ""))}
          className="min-h-11 rounded-full">{pending ? "正在保存" : personaOnly ? "完成" : "保存"}</Button>
      </fieldset>
    </form>
  );
}
