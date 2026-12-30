import { Check } from "@/components/ui/icons";
import { DropdownMenu } from "radix-ui";
import { useState } from "react";
import { isPhone } from "@/lib/phone";
import { Button } from "@/components/ui/button";
import { Glyph } from "@/components/ui/glyph";
import { DesktopIcon } from "@/components/ui/desktop-icon";
import { tapHaptic } from "@/lib/haptics";
import { changePage } from "@/lib/page-transition";
import { cn } from "@/lib/utils";
import { useGoalCompletion } from "./goal-completion";
import { term } from "@/lib/skin-theme";

type Priority = "tracking" | "goals";
const subtitleKey = "sprout.goals.subtitles.v1";
const priorityKey = "sprout.goals.priority.v1";
const optionClass = "flex min-h-11 cursor-pointer items-center gap-2 rounded-xl px-2.5 outline-none data-highlighted:bg-black/7 dark:data-highlighted:bg-white/12";

function readPreference(key: string) {
  try { return localStorage.getItem(key); } catch { return null; }
}

function savePreference(key: string, value: string) {
  try { localStorage.setItem(key, value); } catch { /* Continue with this tab's preferences. */ }
}

export function useGoalView() {
  const [subtitles, setSubtitles] = useState(() => readPreference(subtitleKey) !== "hidden");
  const [priority, setPriority] = useState<Priority>(() => readPreference(priorityKey) === "goals" ? "goals" : "tracking");
  const [{ completed, completedVisit }, setCompletedView] = useState({ completed: false, completedVisit: 0 });
  const completion = useGoalCompletion(completedVisit);
  return {
    subtitles, priority, completed, completedVisit, completion,
    setCompleted(next: boolean) {
      setCompletedView((current) => current.completed === next ? current : { completed: next, completedVisit: current.completedVisit + 1 });
    },
    changeSubtitles(visible: boolean) {
      setSubtitles(visible);
      savePreference(subtitleKey, visible ? "visible" : "hidden");
    },
    changePriority(next: Priority) {
      setPriority(next);
      savePreference(priorityKey, next);
    },
  };
}

export type GoalView = ReturnType<typeof useGoalView>;

export function GoalOptions({ view, className, desktop = false }: {
  /** The desktop page header: a flat #efefef 36 pt circle with the 17.5 pt ellipsis. */
  desktop?: boolean; view: GoalView; className?: string }) {
  return (
    <DropdownMenu.Root modal={false}>
      <DropdownMenu.Trigger asChild>
        <Button type="button" size="icon" variant="glass" aria-label={`${term.goal}显示选项`} title={`${term.goal}显示选项`} onPointerDown={tapHaptic}
          className={cn(desktop
            ? "size-10 border-0 bg-[#efefef] p-0 text-[#111112] shadow-none backdrop-blur-none hover:bg-[#e8e8e8] dark:bg-white/10 dark:text-[#f2f2f4] dark:hover:bg-white/15"
            : "size-10 bg-white/60 p-0 text-[#101010] dark:bg-[#262626]/60 dark:text-[#f4f4f4]", className)}>
          {desktop ? <DesktopIcon name="ellipsis" size={21} /> : <Glyph name="more" size={26} />}
        </Button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content align="end" sideOffset={8} collisionPadding={12} aria-label={`${term.goal}显示选项`}
          className="sprout-menu z-50 flex w-52 max-h-[var(--radix-dropdown-menu-content-available-height)] flex-col overflow-y-auto rounded-[22px] border border-black/10 bg-white/95 p-2 text-sm text-stone-900 shadow-lg backdrop-blur-xl dark:border-white/15 dark:bg-[#262626]/95 dark:text-stone-100">
          <DropdownMenu.RadioGroup aria-label="副标题" value={view.subtitles ? "visible" : "hidden"}
            onValueChange={(value) => view.changeSubtitles(value === "visible")}>
            <GoalOption value="visible">显示副标题</GoalOption>
            <GoalOption value="hidden">隐藏副标题</GoalOption>
          </DropdownMenu.RadioGroup>
          <DropdownMenu.Separator className="mx-2 my-1 border-t border-black/10 dark:border-white/15" />
          <DropdownMenu.RadioGroup aria-label="优先显示" value={view.priority}
            onValueChange={(value) => view.changePriority(value === "goals" ? "goals" : "tracking")}>
            <DropdownMenu.Label className="px-2.5 pt-1.5 pb-0.5 text-xs text-stone-600 dark:text-stone-400">优先显示</DropdownMenu.Label>
            <GoalOption value="tracking">{term.tracking}</GoalOption>
            <GoalOption value="goals">{term.goal}</GoalOption>
          </DropdownMenu.RadioGroup>
          <DropdownMenu.Separator className="mx-2 my-1 border-t border-black/10 dark:border-white/15" />
          <DropdownMenu.Group>
            <DropdownMenu.Item className={optionClass} onSelect={() => { if (isPhone()) changePage("push", () => view.setCompleted(true)); else view.setCompleted(true); }}>
              <span className="size-4 shrink-0" aria-hidden="true" />
              已完成{term.goal}
            </DropdownMenu.Item>
          </DropdownMenu.Group>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}

function GoalOption({ value, children }: { value: string; children: string }) {
  return (
    <DropdownMenu.RadioItem value={value} className={optionClass}>
      <span className="grid size-4 shrink-0 place-items-center" aria-hidden="true">
        <DropdownMenu.ItemIndicator><Check className="size-4" /></DropdownMenu.ItemIndicator>
      </span>
      {children}
    </DropdownMenu.RadioItem>
  );
}
