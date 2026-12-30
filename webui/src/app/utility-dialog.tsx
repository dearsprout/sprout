import { AlertCard } from "@/components/ui/alert-card";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { ImageImport } from "@/features/library/image-import";
import { ChatVideoImport } from "@/features/library/video-import";

export type Utility = "attach" | "dictate";

const utilities = {
  attach: { title: "添加文件", description: "从设备选择图片或视频，或查看当前会话的工作区文件。" },
  dictate: { title: "语音输入", description: "语音输入暂时不可用。你可以在输入框中发送文字。" },
};

export function UtilityDialog({ kind, sessionID, description, close, openFiles }: { kind: Utility; sessionID?: string; description?: string; close: () => void; openFiles: () => void }) {
  if (kind === "dictate") return <AlertCard title={utilities.dictate.title} message={description || utilities.dictate.description} close={close} />;
  return (
    <Dialog open onOpenChange={(value) => !value && close()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{utilities[kind].title}</DialogTitle>
          <DialogDescription>{description || utilities[kind].description}</DialogDescription>
        </DialogHeader>
        <ImageImport sessionID={sessionID} attachToChat onImported={close} />
        <ChatVideoImport sessionID={sessionID} onImported={close} />
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => { close(); openFiles(); }}>工作区文件</Button>
          <Button type="button" onClick={close}>关闭</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
