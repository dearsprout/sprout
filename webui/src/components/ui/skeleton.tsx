import { useRef, type CSSProperties, type ReactNode } from "react";
import { cn } from "@/lib/utils";
import { useHandover } from "./use-handover";
import { term } from "@/lib/skin-theme";

/**
 * Placeholders traced from iOS `Design/Loading.swift`. Shapes use `.sprout-bone` (index.css), which carries
 * the shared 1.4 s sweep; the group is one status for assistive technology, like `.shimmering()`.
 */
export function Shimmer({ label = "正在加载", className, children, testID }: {
  label?: string; className?: string; children: ReactNode; testID?: string;
}) {
  const element = useRef<HTMLDivElement>(null);
  useHandover(element);
  return <div ref={element} role="status" aria-label={label} data-testid={testID} data-placeholder="" className={cn("flex min-w-0 flex-col", className)}>
    <div aria-hidden="true" className="contents">{children}</div>
  </div>;
}

/** A capsule (radius = half the height), circle or rounded rectangle of a fixed or full width. */
export function Bone({ width, height, radius, className }: {
  width?: number | string; height: number; radius?: number; className?: string;
}) {
  const style: CSSProperties = {
    width: width ?? "100%", maxWidth: "100%", height, borderRadius: radius ?? height / 2,
  };
  return <span className={cn("sprout-bone", className)} style={style} />;
}

/** Feed post: round icon, four text lines, a large image or two side by side, then the action row. */
export function FeedSkeletonRow({ wideImage = true }: { wideImage?: boolean }) {
  return <div className="flex min-w-0 items-start gap-3 py-3.5">
    <Bone width={34} height={34} />
    <div className="flex min-w-0 flex-1 flex-col gap-[9px]">
      <Bone width={230} height={13} />
      <Bone height={13} />
      <Bone height={13} />
      <Bone width={180} height={13} />
      {wideImage ? <Bone height={190} radius={12} /> : <div className="flex gap-2">
        <Bone height={120} radius={12} className="min-w-0 flex-1" />
        <Bone height={120} radius={12} className="min-w-0 flex-1" />
      </div>}
      <div className="flex items-center gap-4">
        <Bone width={24} height={12} />
        <Bone width={44} height={12} />
        <span className="flex-1" />
        <Bone width={36} height={12} />
      </div>
    </div>
  </div>;
}

/** Ideas row: a square icon and three text lines. */
export function IdeaSkeletonRow() {
  return <div className="flex min-w-0 items-start gap-3 py-2.5">
    <Bone width={34} height={34} radius={8} />
    <div className="flex min-w-0 flex-1 flex-col gap-2">
      <Bone width={160} height={13} />
      <Bone height={11} />
      <Bone width={220} height={11} />
    </div>
  </div>;
}

/** Goal placeholder rows under a real group title: a checkbox square and two lines, 44 points each. */
export function GoalSkeletonRows({ widths }: { widths: readonly number[] }) {
  return <div aria-hidden="true" className="flex flex-col gap-[9px]">
    {widths.map((width) => <div key={width} className="flex h-11 items-start gap-2.5">
      <Bone width={22} height={22} radius={5} />
      <div className="flex min-w-0 flex-col gap-[7px]">
        <Bone width={width} height={13} />
        <Bone width={width + 70} height={11} />
      </div>
    </div>)}
  </div>;
}

/** Feed first load (and the lazy page's fallback): two posts, wide image first. */
export function FeedSkeleton() {
  return <Shimmer label={`正在加载${term.feed}`} testID="feed-loading"><FeedSkeletonRow /><FeedSkeletonRow wideImage={false} /></Shimmer>;
}

/** Ideas page before its code arrives: the real title, then the three runnable-idea placeholders. */
export function IdeasSkeleton() {
  return <div className="flex min-w-0 flex-col">
    <h1 className="text-[25px] leading-[30px] font-bold">{term.idea}</h1>
    <Shimmer label={`正在加载${term.idea}`} testID="ideas-loading"><IdeaSkeletonRow /><IdeaSkeletonRow /><IdeaSkeletonRow /></Shimmer>
  </div>;
}
