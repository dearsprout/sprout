import { useState } from "react";
import type { CardOf } from "@/client/api";
import { Button } from "@/components/ui/button";
import { Failure } from "@/components/ui/feedback";
import { SkinPreview } from "@/features/identity/settings-skins";
import { revertSkin, useSkins } from "@/features/identity/skins";
import type { BubbleSource } from "@/lib/skin-theme";

/** The skin the assistant changed to, with the way back to the one before (iOS `SkinChangeCard`). */
export function SkinChangeCard({ reference, radius, fill }: { reference: CardOf<"skin">; radius: string; fill?: string }) {
  const { directory, saving, failure } = useSkins();
  const [asked, setAsked] = useState(false);
  const skin = directory?.skins?.find(({ id }) => id === reference.skinId);
  const { previousSkinId } = reference;
  return <li className="flex w-[300px] max-w-full flex-col gap-3 p-[15px]" style={{ borderRadius: radius, backgroundColor: fill }}>
    {skin && <SkinPreview skin={skin} />}
    <p className="font-semibold">已换上「{reference.name}」</p>
    {previousSkinId && directory?.selection.skinId === reference.skinId && <Button type="button" variant="quiet" disabled={saving}
      className="min-h-11 w-full rounded-full bg-white text-[15px] font-semibold hover:bg-white/80 dark:bg-[#3a3a3c] dark:hover:bg-[#444446]"
      onClick={() => { setAsked(true); void revertSkin(previousSkinId, (reference.previousBubbleSource ?? "skin") as BubbleSource); }}>
      换回「{reference.previousName ?? "上一套"}」
    </Button>}
    {asked && failure && <Failure message={failure} />}
  </li>;
}
