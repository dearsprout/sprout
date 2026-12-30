import { useEffect, useState } from "react";

export const allowedAvatarImages = "image/png,image/jpeg,image/gif,image/webp";
export const avatarFileError = "请选择 8 MiB 内的 PNG、JPEG、GIF 或 WebP 文件。";
const imageTypes = new Set(allowedAvatarImages.split(","));

export function validAvatarFile(file: File) {
  return imageTypes.has(file.type) && file.size > 0 && file.size <= 8 * 1024 * 1024;
}

export function useAvatarPreview(file?: File) {
  const [url, setURL] = useState<string>();
  useEffect(() => {
    if (!file) {
      setURL(undefined);
      return;
    }
    const objectURL = URL.createObjectURL(file);
    setURL(objectURL);
    return () => URL.revokeObjectURL(objectURL);
  }, [file]);
  return url;
}
