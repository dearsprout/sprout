import type { MouseEvent as ReactMouseEvent, ReactNode } from "react";
import type { ServiceModelSettings } from "@/client/api";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";
import { ModelSetupCard } from "./model-setup";
import { onboardingFailedWork } from "./use-onboarding";
import type { OnboardingControl } from "./use-onboarding";

/**
 * First-run controls under the primary chat. The welcome itself is ordinary assistant messages; these cover a service
 * without a model and a failed round. What to do next is offered by the assistant with its own quick replies.
 */
export function OnboardingControls({ onboarding, assistant, mobile, keepFocus, onModelsUpdated }: {
  onboarding: OnboardingControl; assistant: string; mobile: boolean; keepFocus: (event: ReactMouseEvent) => void;
  onModelsUpdated?: (snapshot: ServiceModelSettings) => void;
}) {
  const { state, notice, changing } = onboarding;
  if (notice?.kind === "model_unavailable") return <div className="flex min-w-0 flex-col items-start gap-1.5" data-testid="onboarding-model">
    <Bubble mobile={mobile}>你好，我是 {assistant}，很高兴见到你。先给我接上一个模型，就能开始聊天。其他用途会自动配好，以后可以在设置里调整。</Bubble>
    <ModelSetupCard done={(snapshot) => { if (snapshot) onModelsUpdated?.(snapshot); onboarding.start(); }} />
  </div>;
  const failed = notice?.kind === "failed" || onboardingFailedWork(state);
  if (!failed) return null;
  return <div className="flex min-w-0 flex-col items-start gap-1.5" data-testid="onboarding-problem">
    <Bubble mobile={mobile}>刚才想和你打个招呼，没有成功。你可以直接发消息给我，也可以先在设置里检查模型配置。</Bubble>
    <Button type="button" variant="outline" disabled={changing} data-testid="onboarding-start" data-keep-composer-focused
      className="h-auto min-h-11 w-[min(100%,350px)] min-w-0 justify-between whitespace-normal border-dashed text-start wrap-anywhere"
      onMouseDown={keepFocus} onClick={onboarding.start}>
      <span>再打一次招呼</span>
    </Button>
  </div>;
}

/** Looks like the assistant's own messages; it is not stored in the conversation. */
function Bubble({ mobile, children }: { mobile: boolean; children: ReactNode }) {
  return <p className={cn("w-fit rounded-2xl px-[15px] py-[11px] leading-[22px] wrap-anywhere",
    mobile ? "max-w-[calc(100%-21px)] bg-secondary text-lg" : "max-w-[min(100%,560px)] bg-secondary text-base")}>{children}</p>;
}
