import { lazy, Suspense } from "react";
import { Loading } from "@/components/ui/feedback";
import { cn } from "@/lib/utils";

export const loadMarkdown = () => import("react-markdown");
const Markdown = lazy(loadMarkdown);

/** A step's or a scheduled run's Markdown report. */
export function ReportMarkdown({ text, className }: { text: string; className?: string }) {
  return <div className={cn("activity-report min-w-0 text-[15px] leading-6 wrap-anywhere [&_code]:rounded [&_code]:bg-black/6 [&_code]:px-1 dark:[&_code]:bg-white/10 [&_h1]:mt-3 [&_h1]:font-semibold [&_h2]:mt-3 [&_h2]:font-semibold [&_h3]:mt-3 [&_h3]:font-semibold [&_li]:ms-5 [&_ol]:list-decimal [&_p]:my-2 [&_pre]:overflow-x-auto [&_ul]:list-disc", className)}>
    <Suspense fallback={<Loading />}><Markdown>{text}</Markdown></Suspense>
  </div>;
}
