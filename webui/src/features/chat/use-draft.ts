import { useEffect, useLayoutEffect, useRef, useState } from "react";
import type { RefObject } from "react";
import type { Session } from "@/client/api";
import { useDictation } from "@/features/voice/dictation";
import { nativeSurface } from "@/lib/native-shell";
import { useComposerAttachments } from "./composer-attachments";
import { readTextFile } from "./text-file";
import type { CachedChatDraft, ChatDraftSeed, DraftReferences, Submission } from "./submission";

/** What is being written: text, quotes, attachments and dictation. */
export function useDraft({ session, refresh, composerDrafts, mobile, voiceCallActive, onNotice, draftSeed, onDraftSeedConsumed }: {
  session?: Session;
  refresh: () => Promise<unknown>;
  composerDrafts: RefObject<Map<string, CachedChatDraft>>;
  mobile: boolean;
  voiceCallActive: boolean;
  onNotice: (message: string) => void;
  draftSeed?: ChatDraftSeed;
  onDraftSeedConsumed?: () => void;
}) {
  const initialDraft = session && composerDrafts.current.get(session.id);
  const [draft, setDraft] = useState(initialDraft?.text ?? "");
  const tray = useComposerAttachments(Boolean(mobile) || nativeSurface === "quick", onNotice);
  const [adding, setAdding] = useState(false);
  const [{ feedPost, messageReply, goalReference }, setDraftReferences] = useState<DraftReferences>(initialDraft?.references ?? {});
  const [multiline, setMultiline] = useState(false);
  const singleLineWidth = useRef(0);
  const draftValue = useRef(draft);
  const draftReferences = useRef<DraftReferences>(initialDraft?.references ?? {});
  const form = useRef<HTMLFormElement>(null);
  const input = useRef<HTMLTextAreaElement>(null);
  const previousSeed = useRef<typeof draftSeed>(undefined);

  function updateDraft(value: string) {
    draftValue.current = value;
    setDraft(value);
    cacheDraft();
  }

  // Dictation fills the draft after whatever was typed before it started; withdrawing it restores that text.
  const draftBeforeDictation = useRef("");

  // A dictated draft keeps the two-row layout until it is sent or cleared, so the words stay where they appeared.
  const dictated = useRef(false);

  const [dictationSetup, setDictationSetup] = useState(false);

  const dictation = useDictation({
    sessionId: session && !session.archived ? session.id : undefined,
    onText: (text) => {
      dictated.current = Boolean(mobile && text);
      updateDraft(appendDictation(draftBeforeDictation.current, text));
    },
    onNotice,
    onSend: () => form.current?.requestSubmit(),
    onUnconfigured: () => setDictationSetup(true),
  });

  // The phone's composer turns into the recording bar; the desktop keeps its microphone button.
  // Once send is tapped the composer is back and its send button spins until the words arrive.
  const dictationSending = Boolean(mobile) && dictation.sending;

  const recordingBar = Boolean(mobile) && dictation.active && !dictationSending;

  // Leaving the app drops a recording, as on iOS. Another desktop tab may be read while dictating.
  const cancelDictation = useRef(dictation.cancel);

  cancelDictation.current = dictation.cancel;

  useEffect(() => {
    if (!mobile || !dictation.active) return;
    const leave = () => { if (document.hidden) cancelDictation.current(); };
    document.addEventListener("visibilitychange", leave);
    return () => document.removeEventListener("visibilitychange", leave);
  }, [mobile, dictation.active]);

  // A call takes the microphone: dictation in progress is withdrawn (iOS `startVoiceCall` cancels it).
  useEffect(() => {
    if (voiceCallActive) dictation.cancel();
    // Only when a call begins.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [voiceCallActive]);

  function toggleDictation() {
    if (dictation.phase === "idle") draftBeforeDictation.current = draftValue.current;
    if (mobile) input.current?.blur();
    dictation.toggle();
  }

  /** The bin on the recording bar: the draft goes back to what was typed before. */
  function discardDictation() {
    dictation.cancel();
    if (draftValue.current !== draftBeforeDictation.current) updateDraft(draftBeforeDictation.current);
  }

  function openAddPanel() {
    input.current?.blur();
    tray.refresh();
    setAdding(true);
  }

  /** Pictures and videos go to the tray, small text files join the draft. */
  async function addFiles(files: readonly File[]) {
    input.current?.focus({ preventScroll: true });
    const rest: File[] = [];
    for (const file of files) {
      if (file.type.startsWith("video/")) tray.add([file], true);
      else if (file.type.startsWith("image/") && file.type !== "image/svg+xml") tray.add([file], false);
      else rest.push(file);
    }
    let refused = false;
    for (const file of rest) {
      try {
        const text = await readTextFile(file);
        updateDraft([draftValue.current, text].filter(Boolean).join("\n\n").slice(0, 32_000));
      } catch {
        refused = true;
      }
    }
    if (refused) onNotice("只能添加图片、MP4 视频和小于 24 KB 的文本文件。");
  }

  function updateDraftReferences(next: DraftReferences) {
    draftReferences.current = next;
    setDraftReferences(next);
    cacheDraft();
  }

  function cacheDraft() {
    if (!session) return;
    const { feedPost, messageReply, goalReference } = draftReferences.current;
    if (!draftValue.current && !feedPost && !messageReply && !goalReference) composerDrafts.current.delete(session.id);
    else composerDrafts.current.set(session.id, { text: draftValue.current, references: draftReferences.current });
  }

  /** Puts an unsent message back, unless something else is being written. `open` is the conversation on screen. */
  function restoreDraft(submission: Submission, open?: string) {
    if (submission.messageReply && open !== submission.messageReply.sessionID) return;
    if (submission.goalReference && open !== submission.goalReference.targetSessionId) return;
    if (draftValue.current || draftReferences.current.feedPost || draftReferences.current.messageReply || draftReferences.current.goalReference || !tray.isEmpty()) return;
    updateDraft(submission.text);
    tray.restore(submission.media);
    updateDraftReferences({ feedPost: submission.feedPost, messageReply: submission.messageReply, goalReference: submission.goalReference });
  }

  function clearDraft() {
    updateDraft("");
    updateDraftReferences({});
  }

  useLayoutEffect(() => {
    if (!draftSeed || draftSeed === previousSeed.current || (draftSeed.targetSessionID && draftSeed.targetSessionID !== session?.id)) return;
    previousSeed.current = draftSeed;
    const text = draftSeed.goalReference?.intent === "add_subgoal"
      ? (draftValue.current.trim() ? draftValue.current : draftSeed.text)
      : [draftValue.current, draftSeed.text].filter(Boolean).join("\n\n").slice(0, 32_000);
    updateDraft(text);
    if (draftSeed.feedPost || draftSeed.goalReference) {
      updateDraftReferences({
        ...draftReferences.current,
        feedPost: draftSeed.feedPost ?? draftReferences.current.feedPost,
        goalReference: draftSeed.goalReference ?? draftReferences.current.goalReference,
      });
    }
    if (draftSeed.focus) {
      input.current?.focus({ preventScroll: true });
      input.current?.setSelectionRange(text.length, text.length);
    }
    onDraftSeedConsumed?.();
  }, [draftSeed, onDraftSeedConsumed, session?.id]);

  // A quoted message can only be answered in its own conversation.
  useLayoutEffect(() => {
    const reply = draftReferences.current.messageReply;
    if (reply && reply.sessionID !== session?.id) updateDraftReferences({ ...draftReferences.current, messageReply: undefined });
  }, [session?.id, refresh]);

  // One line keeps add, text, microphone and send in a row. Once the text wraps it takes the top row and
  // the buttons drop to a bottom row; deleting back to one line returns (about 175 ms).
  useLayoutEffect(() => {
    const field = input.current;
    // The recording bar moves the text to its own row; the one-line width is measured without it.
    if (!field || recordingBar) return;
    if (!draft) dictated.current = false;
    if (dictated.current) {
      setMultiline(true);
      return;
    }
    const style = getComputedStyle(field);
    const line = Number.parseFloat(style.lineHeight) || 24;
    const padding = Number.parseFloat(style.paddingTop) + Number.parseFloat(style.paddingBottom);
    if (!multiline) {
      singleLineWidth.current = field.clientWidth;
      // An empty field measures its placeholder, which must not count as text.
      if (draft && field.scrollHeight - padding > line * 1.5) setMultiline(true);
      return;
    }
    if (draft.includes("\n")) return;
    if (!draft) {
      setMultiline(false);
      return;
    }
    const context = document.createElement("canvas").getContext("2d");
    if (!context) return;
    context.font = style.font;
    if (context.measureText(draft).width <= singleLineWidth.current - 2) setMultiline(false);
  }, [draft, multiline, recordingBar]);

  const visibleReply = messageReply && messageReply.sessionID === session?.id ? messageReply : undefined;
  // Goal references are sent from the chat that owns them.
  const goalReferenceBlocked = (reference: NonNullable<DraftReferences["goalReference"]>) => reference.targetSessionId !== session?.id;
  const blockedGoalReference = goalReference && goalReferenceBlocked(goalReference);
  const hasDraftText = draft.trim().length > 0;

  // A picture may go without text.
  const hasContent = hasDraftText || tray.items.length > 0;

  return {
    draft, draftValue, draftReferences, feedPost, messageReply, visibleReply, goalReference, goalReferenceBlocked, blockedGoalReference,
    hasDraftText, hasContent, tray, adding, setAdding, multiline, form, input, dictation, dictationSetup, setDictationSetup, dictationSending, recordingBar,
    updateDraft, updateDraftReferences, restoreDraft, clearDraft, toggleDictation, discardDictation, openAddPanel, addFiles,
  };
}

/** Joins dictated text to the earlier draft: no app after CJK text or existing whitespace. */
function appendDictation(before: string, text: string) {
  if (!text) return before;
  if (!before || /[\s\u3000-\u9fff\uff00-\uffef]$/.test(before)) return before + text;
  return before + " " + text;
}
