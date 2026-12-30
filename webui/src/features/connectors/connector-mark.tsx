import { useState } from "react";
import type { Connector } from "@/client/api";
import { cn } from "@/lib/utils";

// The icon endpoint serves opaque app tiles and transparent marks (including its SVG fallbacks).
function isOpaqueIcon(image: HTMLImageElement) {
  const canvas = document.createElement("canvas");
  canvas.width = image.naturalWidth;
  canvas.height = image.naturalHeight;
  const context = canvas.getContext("2d");
  if (!context) return false;
  try {
    context.drawImage(image, 0, 0);
    const { data } = context.getImageData(0, 0, canvas.width, canvas.height);
    for (let i = 3; i < data.length; i += 4) {
      if (data[i] !== 255) return false;
    }
    return true;
  } catch {
    return false;
  }
}

function ConnectorImage({ src, size, className, onError }: {
  src: string; size: number; className: string; onError: () => void;
}) {
  const [opaque, setOpaque] = useState(false);
  const side = opaque ? size : size * 0.66;
  return <img src={src} alt="" draggable={false} onError={onError} onLoad={event => setOpaque(isOpaqueIcon(event.currentTarget))}
    style={{ width: side, height: side }} className={`object-contain ${className}`} />;
}

/**
 * The connector's brand icon on a rounded tile (`icon.url`, `icon.darkUrl` in the dark theme), or its initial when
 * the service has none or the image fails to load (docs/tech/extensions.md).
 */
export function ConnectorMark({ connector, size, className }: { connector: Pick<Connector, "name" | "icon">; size: number; className?: string }) {
  const [failed, setFailed] = useState<string>();
  const { url, darkUrl } = connector.icon ?? {};
  const showsIcon = Boolean(url) && failed !== url;
  const image = (src: string, className: string) => <ConnectorImage key={src} src={src} size={size} className={className} onError={() => setFailed(url)} />;
  return <span aria-hidden="true" data-connector-icon={showsIcon ? "brand" : "initial"}
    style={{ width: size, height: size, borderRadius: size * 0.27, fontSize: size * 0.44 }}
    className={cn("grid shrink-0 place-items-center overflow-hidden bg-[#f4f4f6] font-semibold text-[#111112] dark:bg-[#1a1a1a] dark:text-[#f4f4f4]", className)}>
    {showsIcon && url ? <>
      {image(url, darkUrl ? "dark:hidden" : "")}
      {darkUrl && image(darkUrl, "hidden dark:block")}
    </> : connector.name.charAt(0).toUpperCase()}
  </span>;
}
