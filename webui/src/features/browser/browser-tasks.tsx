import { lazy, Suspense } from "react";
import { Loading } from "@/components/ui/feedback";

const BrowserPanel = lazy(() => import("./browser-panel"));

export function BrowserTasks({ sessionID, foregroundWork = false, desktop = false }: { sessionID?: string; foregroundWork?: boolean; desktop?: boolean }) {
  if (!sessionID) return <p className="px-4 py-3 text-sm text-muted-foreground">选择会话后可查看浏览器任务。</p>;
  return <Suspense fallback={<Loading page />}><BrowserPanel key={sessionID} sessionID={sessionID} foregroundWork={foregroundWork} desktop={desktop} /></Suspense>;
}
