import { lazy, Suspense } from "react";
import type { RefObject } from "react";
import { api } from "@/client/api";
import type { Artifact, GoalIntent, IdeaSelection, Message, MessageCard, OwnedGoal, Session } from "@/client/api";
import { Dialog, DialogContent, DialogDescription, DialogTitle, sheetContentMotion, sheetOverlayMotion } from "@/components/ui/dialog";
import { ApprovalDialog } from "@/features/approvals/approvals";
import { GoalReferenceDetails } from "@/features/goals/goals";
import { FileDetail, previewArtifact } from "@/features/library/file-detail";
import { MailThreadReference } from "@/features/mailbox/mailbox";
import { TaskDetails } from "@/features/tasks/task-details";
import { cn } from "@/lib/utils";
import { FeedPostReference } from "./feed-post-reference";
import { DeleteExplanation, rememberDeleteExplained } from "./message-menu";
import { conversationMedia } from "./message-media";
import { PictureViewer } from "./picture-viewer";
import type { PictureReply } from "./picture-viewer";

const BrowserReference = lazy(() => import("@/features/browser/browser-reference").then(({ BrowserReference }) => ({ default: BrowserReference })));

const IdeaReferenceDetails = lazy(() => import("@/features/ideas/ideas").then(({ IdeaReferenceDetails }) => ({ default: IdeaReferenceDetails })));

/** What is open over the chat. */
export type ChatSelection = {
  attachment?: string;
  reference?: MessageCard;
  approval?: { id: string; sessionID: string };
  /** A message whose first deletion is being explained. */
  deleting?: string;
};

/** Pictures, files, approvals and quoted records opened from the chat. Each shows over it, so closing one returns there. */
export function ChatDetails({ session, messages, selection, select, mobile, scrollPanel, inventoryRevision, canReply, replyToPicture, refresh,
  deleteMessage, editTask, onGoalConversation, executeIdea }: {
  session?: Session;
  messages: Message[];
  selection: ChatSelection;
  select: (change: ChatSelection) => void;
  mobile: boolean;
  scrollPanel: RefObject<HTMLElement | null>;
  inventoryRevision: number;
  canReply: boolean;
  replyToPicture: (item: Artifact, reply: PictureReply) => void;
  refresh: () => Promise<unknown>;
  deleteMessage: (id: string) => void;
  editTask: (title: string) => void;
  onGoalConversation?: (goal: OwnedGoal, intent?: GoalIntent) => void;
  executeIdea?: (id: string, selection: IdeaSelection, requestID: string) => Promise<void>;
}) {
  const { reference: selectedReference, approval: selectedApproval, deleting: explainDelete } = selection;
  const attachment = selection.attachment
    ? messages.flatMap((message) => message.attachments ?? []).find((item) => item.id === selection.attachment)
    : undefined;
  // Phones open a picture in its own viewer, everything else as a file.
  const picture = mobile && attachment?.status === "ready" && (attachment.mediaType.startsWith("image/") || attachment.mediaType === "video/mp4") ? attachment : undefined;

  return (
    <>
      {session && picture && <PictureViewer key={picture.id} item={picture} sessionID={session.id}
        items={conversationMedia(messages)} card={(id) => scrollPanel.current?.querySelector<HTMLElement>(`[data-attachment="${CSS.escape(id)}"]`)}
        canReply={canReply} reply={replyToPicture}
        removed={() => void refresh().catch(() => undefined)} onClosed={() => select({ attachment: undefined })} />}
      {session && attachment && !picture && (
        <Dialog open onOpenChange={(open) => { if (!open) select({ attachment: undefined }); }}>
          <DialogContent showCloseButton={false} motion={!mobile} overlayProps={mobile ? { className: sheetOverlayMotion } : undefined}
            className={mobile ? cn("inset-0 h-dvh w-full max-w-none translate-x-0 translate-y-0 overflow-hidden rounded-none p-0 ring-0", sheetContentMotion) : "flex h-[min(82dvh,760px)] max-w-3xl flex-col gap-0 overflow-hidden rounded-[28px] p-0"}>
            <DialogTitle className="sr-only">{attachment.name}</DialogTitle>
            <DialogDescription className="sr-only">消息附件</DialogDescription>
            <FileDetail key={attachment.id} form="plain" desktop={!mobile} item={previewArtifact(session.id, attachment, attachment.mediaType === "video/mp4" ? async () => {
              await api.deleteArtifact(session.id, attachment.id);
              void refresh().catch(() => undefined);
            } : undefined)} backLabel="返回对话" close={() => select({ attachment: undefined })} />
          </DialogContent>
        </Dialog>
      )}
      {explainDelete && (
        <DeleteExplanation cancel={() => select({ deleting: undefined })} confirm={() => {
          const id = explainDelete;
          select({ deleting: undefined });
          rememberDeleteExplained();
          deleteMessage(id);
        }} />
      )}
      {selectedApproval && selectedApproval.sessionID === session?.id && (
        <ApprovalDialog sessionID={session.id} approvalID={selectedApproval.id} close={() => select({ approval: undefined })} />
      )}
      {session && selectedReference && (
        <Suspense fallback={null}>
          {selectedReference.kind === "task" && (
            <TaskDetails key={selectedReference.id} id={selectedReference.id} title={selectedReference.title}
              sessionID={session.id} close={() => select({ reference: undefined })} edit={(task) => { select({ reference: undefined }); editTask(task.title); }} />
          )}
          {selectedReference.kind === "mail_thread" && (
            <MailThreadReference key={selectedReference.id} id={selectedReference.id} close={() => select({ reference: undefined })} />
          )}
          {selectedReference.kind === "browser_run" && (
            <BrowserReference key={selectedReference.id} id={selectedReference.id} title={selectedReference.title}
              sessionID={session.id} close={() => select({ reference: undefined })} />
          )}
          {selectedReference.kind === "idea" && (
            <IdeaReferenceDetails key={selectedReference.id} reference={selectedReference} execute={executeIdea}
              close={() => select({ reference: undefined })} />
          )}
          {selectedReference.kind === "feed_post" && (
            <FeedPostReference key={selectedReference.id} id={selectedReference.id} title={selectedReference.title}
              close={() => select({ reference: undefined })} />
          )}
          {selectedReference.kind === "goal" && selectedReference.sessionId && (
            <GoalReferenceDetails key={JSON.stringify([selectedReference.sessionId, selectedReference.id])}
              title={selectedReference.title} inventoryRevision={inventoryRevision}
              target={{ sessionId: selectedReference.sessionId, goalId: selectedReference.id }}
              close={() => select({ reference: undefined })} discussGoal={onGoalConversation && ((goal, intent) => {
                select({ reference: undefined });
                onGoalConversation(goal, intent);
              })} />
          )}
        </Suspense>
      )}
    </>
  );
}
