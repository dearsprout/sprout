import type { ComponentProps, SVGProps } from "react";
import { cn } from "@/lib/utils";
import { Glyph } from "./glyph";

/** The handset of the call buttons. */
export function PhoneIcon({ strokeWidth: _weight, width, height, className, style, ...props }: Omit<SVGProps<SVGSVGElement>, "name">) {
  return <Glyph name="phone" width={width ?? 26} height={height ?? width ?? 26} className={className} style={{ width: undefined, height: undefined, ...style }} {...props} />;
}

/** Hang up: the same handset laid face down. */
export function PhoneDownIcon({ className, ...props }: ComponentProps<typeof PhoneIcon>) {
  return <PhoneIcon className={cn("rotate-[135deg]", className)} {...props} />;
}
