import { useEffect, useMemo, useRef, useState } from "react";
import type { RefObject } from "react";
import { APIError, api, ConnectionError, isConnectionFailure } from "@/client/api";
import type { Message, Session, Work } from "@/client/api";
import { errorMessage, isActiveWork } from "@/client/format";
import type { useConnectionRecovery } from "@/features/connection/use-connection-recovery";
import { sendWithAttachments, sentPictures } from "./composer-attachments";
import { outgoingContent, replyInput, submissionFailure } from "./submission";
import type { FailedSend, Outgoing, Submission } from "./submission";
import { term } from "@/lib/skin-theme";

export type StartSideChat = (input: { id: string; text: string; model?: string; attachments?: string[]; stickerId?: string }) => Promise<{ session: Session; work: Work }>;
export type ActiveConversation = RefObject<{ id?: string; refresh: () => Promise<unknown> }>;

/** Sends messages one after another and keeps what is on its way, what was taken and what failed. */
export function useMessageQueue({ session, messages, work, sessionWork, historical, hasTextModel, modelOverride, recovery, startSideChat,
  onActivity, activeConversation, mounted, scrollPanel, scrollToLatest, restoreDraft, setError, onboardingWorkID }: {
  session?: Session;
  messages: Message[];
  work: Work[];
  sessionWork: Work[];
  historical: boolean;
  hasTextModel: boolean;
  modelOverride?: string;
  recovery: ReturnType<typeof useConnectionRecovery>;
  startSideChat?: StartSideChat;
  onActivity: (session: Session, adopt?: boolean, composerClosed?: boolean) => void;
  activeConversation: ActiveConversation;
  mounted: RefObject<boolean>;
  scrollPanel: RefObject<HTMLElement | null>;
  scrollToLatest: () => void;
  restoreDraft: (submission: Submission, open?: string) => void;
  setError: (message: string) => void;
  onboardingWorkID?: string;
}) {
  const [submitting, setSubmitting] = useState(false);
  const [outgoing, setOutgoing] = useState<Outgoing[]>([]);
  const [acceptedWork, setAcceptedWork] = useState<Work[]>([]);
  const [failures, setFailures] = useState<FailedSend[]>([]);
  const pending = useRef<Submission[]>([]);
  const blockedFirst = useRef<string>(undefined);
  const queuedIDs = useRef(new Set<string>());
  const replyModels = useRef(new Map<string, string | undefined>());
  const flushing = useRef(false);
  const targetSession = useRef(session);
  const announcedSession = useRef(session?.id);
  const pendingWork = useMemo(() => acceptedWork.filter((item) => isActiveWork(item.state) && !sessionWork.some((known) => known.id === item.id)), [acceptedWork, sessionWork]);
  // Active non-onboarding chat turn on the current session that can accept mid-turn steering.
  const activeSteerWork = useMemo(() => {
    const candidates = [...sessionWork, ...pendingWork];
    return candidates.find((item) => item.kind === "chat" && !item.parentId && isActiveWork(item.state) && item.id !== onboardingWorkID);
  }, [sessionWork, pendingWork, onboardingWorkID]);
  const steerWorkRef = useRef(activeSteerWork);
  steerWorkRef.current = activeSteerWork;

  // Each message on its way pairs with the first newer stored user message, in send order.
  const { visibleOutgoing, deliveredOutgoing } = useMemo(() => {
    const used = new Set<string>();
    const visible: Outgoing[] = [];
    const delivered: string[] = [];
    for (const item of outgoing) {
      if (item.sessionID !== session?.id) continue;
      const stored = messages.find((message) => message.role === "user" && message.seq > item.after && !used.has(message.id));
      if (stored) {
        used.add(stored.id);
        delivered.push(item.id);
        // The sent picture stays in view while its stored copy loads.
        item.media?.forEach(({ preview }, index) => {
          const attachment = stored.attachments?.[index];
          if (preview && attachment) sentPictures.set(attachment.id, preview);
        });
      } else visible.push(item);
    }
    return { visibleOutgoing: historical ? [] : visible, deliveredOutgoing: delivered };
  }, [outgoing, messages, session?.id, historical]);

  useEffect(() => {
    if (deliveredOutgoing.length) setOutgoing((previous) => previous.filter((item) => !deliveredOutgoing.includes(item.id)));
  }, [deliveredOutgoing]);

  useEffect(() => {
    const observed = new Set(work.map((item) => item.id));
    setAcceptedWork((previous) => previous.some((item) => observed.has(item.id))
      ? previous.filter((item) => !observed.has(item.id)) : previous);
  }, [work, acceptedWork.length]);

  useEffect(() => {
    if (submitting) return;
    const next = failures.find((item) => item.connection)?.submission;
    if (next) restoreDraft(next, activeConversation.current.id);
  }, [failures, submitting]);

  function queueMessage(submission: Submission) {
    if (historical || queuedIDs.current.has(submission.id)) return;
    scrollToLatest();
    queuedIDs.current.add(submission.id);
    const sentTo = (targetSession.current ?? session)?.id;
    const after = messages.reduce((newest, message) => Math.max(newest, message.seq), 0);
    setOutgoing((previous) => previous.some((item) => item.id === submission.id) ? previous
      : [...previous, { id: submission.id, sessionID: sentTo, text: submission.text, media: submission.media, ...outgoingContent(submission),
          createdAt: new Date().toISOString(), after }]);
    if (blockedFirst.current === submission.id) {
      blockedFirst.current = undefined;
      pending.current.unshift(submission);
    } else pending.current.push(submission);
    if (flushing.current || blockedFirst.current) return;
    // Serialize acceptance requests while the server queues model work independently.
    flushing.current = true;
    setSubmitting(true);
    void flushMessages();
  }

  async function flushMessages() {
    try {
      for (let submission = pending.current.shift(); submission; submission = pending.current.shift()) {
        let first = false;
        try {
          if (recovery.isPaused()) throw new ConnectionError("连接已暂停。");
          const { feedPost: _reference, messageReply: reply, goalReference: goal, media, sticker, ...payload } = submission;
          let target = targetSession.current ?? session;
          if (reply && target?.id !== reply.sessionID) throw new Error("请在原对话中回复这条消息。");
          if (goal && target?.id !== goal.targetSessionId) throw new Error(`请在主聊天中讨论这个${term.goal}。`);
          let accepted: Work;
          if (!target && startSideChat) {
            first = true;
            const started = await sendWithAttachments(media, (attachments) => startSideChat({ ...payload, attachments, stickerId: sticker?.id }));
            target = started.session;
            accepted = started.work;
            const opened = started.session.id;
            setOutgoing((previous) => previous.map((item) => item.id === submission.id ? { ...item, sessionID: opened } : item));
          } else {
            if (!target) throw new Error("请先读取主聊天。");
            const { id: targetID } = target;
            targetSession.current = target;
            const steerTarget = steerWorkRef.current;
            const canSteer = Boolean(steerTarget && steerTarget.sessionId === targetID && !media?.length && (!payload.model || payload.model === steerTarget.model)
              && !payload.goalCategory && !payload.feedPostId && !reply && !goal);
            const sendNormal = () => sendWithAttachments(media, (attachments) => api.send(targetID, {
              ...payload,
              attachments,
              replyTo: reply && replyInput(reply),
              stickerId: sticker?.id,
              goalReference: goal ? { sessionId: goal.sessionId, goalId: goal.goalId } : undefined,
              goalIntent: goal?.intent,
            }));
            if (canSteer && steerTarget) {
              try {
                accepted = await api.send(targetID, { id: payload.id, text: payload.text, stickerId: sticker?.id, targetWorkId: steerTarget.id });
              } catch (steerError) {
                // Turn may have settled or stopped accepting input right as the user sent; fall back to a normal turn.
                if (steerError instanceof APIError && (steerError.status === 409 || steerError.status === 404)) {
                  accepted = await sendNormal();
                } else {
                  throw steerError;
                }
              }
            } else {
              accepted = await sendNormal();
            }
          }
          targetSession.current = target;
          if (accepted.kind === "chat" && isActiveWork(accepted.state) && accepted.id !== onboardingWorkID) steerWorkRef.current = accepted;
          rememberAccepted(accepted);
          const composerClosed = !mounted.current;
          onActivity(target, !composerClosed && announcedSession.current !== target.id, composerClosed);
          announcedSession.current = target.id;
          const active = activeConversation.current;
          if (mounted.current && active.id === target.id) {
            void active.refresh().catch((failure: unknown) => {
              if (mounted.current && !isConnectionFailure(failure)) setError(errorMessage(failure));
            });
          }
        } catch (failure) {
          const connection = isConnectionFailure(failure);
          const unsent = connection ? pending.current.splice(0) : [];
          for (const item of unsent) queuedIDs.current.delete(item.id);
          // What was not taken leaves the transcript; the failed rows below show it with 重新发送.
          const dropped = new Set([submission.id, ...unsent.map((item) => item.id)]);
          setOutgoing((previous) => previous.filter((item) => !dropped.has(item.id)));
          if (mounted.current) {
            if (connection) recovery.reportFailure();
            // Text goes back to the draft; a sticker has none and waits in its own row.
            const failed = { submission, error: submissionFailure(failure), connection: connection && !submission.sticker };
            setFailures((previous) => connection
              ? [failed, ...unsent.map((queued) => ({ submission: queued, error: queued.sticker ? failed.error : "", connection: !queued.sticker })), ...previous]
              : [...previous, failed]);
            if (!connection && !submission.sticker && !submission.goalCategory && (!submission.feedPostId || submission.messageReply || submission.goalReference)) restoreDraft(submission, activeConversation.current.id);
          }
          if (first) {
            // Later submissions use the new conversation only after the original first message is accepted.
            blockedFirst.current = submission.id;
          }
          if (first || connection) break;
        } finally {
          queuedIDs.current.delete(submission.id);
        }
      }
    } finally {
      flushing.current = false;
      if (mounted.current) setSubmitting(false);
    }
  }

  function rememberAccepted(accepted: Work) {
    if (mounted.current && isActiveWork(accepted.state)) {
      setAcceptedWork((previous) => previous.some((item) => item.id === accepted.id) ? previous : [...previous, accepted]);
    }
  }

  async function chooseReply(messageID: string, choiceID: string) {
    if (historical) return;
    if (!session || !hasTextModel) return;
    const key = `${session.id}/${messageID}/${choiceID}`;
    if (!replyModels.current.has(key)) replyModels.current.set(key, modelOverride);
    const selectionOffset = scrollPanel.current?.scrollTop;
    let accepted: Work;
    try {
      accepted = await api.chooseReply(session.id, messageID, { choiceId: choiceID, model: replyModels.current.get(key) });
    } catch (failure) {
      if (failure instanceof APIError && failure.status < 500) replyModels.current.delete(key);
      if (failure instanceof APIError && failure.status === 409) {
        await activeConversation.current.refresh();
        return;
      }
      throw failure;
    }
    if (!mounted.current || activeConversation.current.id !== session.id) return;
    if (scrollPanel.current?.scrollTop === selectionOffset) scrollToLatest();
    rememberAccepted(accepted);
    onActivity(session, false);
    await activeConversation.current.refresh();
    replyModels.current.delete(key);
  }

  function forgetFailure(id: string) {
    setFailures((previous) => previous.filter((item) => item.submission.id !== id));
  }

  return { outgoing, visibleOutgoing, pendingWork, failures, queueMessage, chooseReply, forgetFailure, isQueued: (id: string) => queuedIDs.current.has(id) };
}
