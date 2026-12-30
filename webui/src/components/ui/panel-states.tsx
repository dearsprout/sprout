import { Bone, Shimmer } from "./skeleton";

/**
 * iOS `PanelCenteredEmpty`: two centred lines, such as "活动 / 暂无活动". It covers the assistant panel's
 * page area (the nearest positioned ancestor) less the 60 pt above the home indicator.
 */
export function PanelCenteredEmpty({ title, detail, testID }: { title: string; detail: string; testID?: string }) {
  return <div role="status" data-testid={testID}
    className="pointer-events-none absolute inset-x-0 top-0 bottom-[60px] flex min-h-[120px] flex-col items-center justify-center gap-1 px-8 text-center">
    <p className="text-[15px] leading-5 font-semibold text-[#101010] dark:text-[#f4f4f4]">{title}</p>
    <p className="text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]">{detail}</p>
  </div>;
}

/**
 * iOS `ProfileActivitySkeleton`: first read of the activity page is laid out like the real one, a group
 * title and rows of an icon and three lines, under the shared sweep; the lower half fades out.
 */
export function ActivitySkeleton() {
  return <Shimmer label="正在读取活动" testID="sprout-profile-activity-loading"
    className="gap-[18px] px-4 pt-3 [mask-image:linear-gradient(to_bottom,black_45%,transparent)]">
    <Bone width={96} height={14} />
    {[170, 210, 170, 210].map((width, row) => <div key={row} className="flex min-w-0 items-start gap-2.5">
      <Bone width={44} height={44} />
      <div className="flex min-w-0 flex-1 flex-col gap-2 pt-[3px]">
        <Bone width={width} height={13} />
        <Bone height={11} />
        <Bone width={60} height={10} />
      </div>
    </div>)}
  </Shimmer>;
}
