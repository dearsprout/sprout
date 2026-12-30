import { useEffect, useState } from "react";
import type { FormEvent } from "react";
import { Loading } from "@/components/ui/feedback";
import type { BrowserPage } from "@/client/api";
import { Button } from "@/components/ui/button";
import { DetentSheet } from "@/components/ui/detent-sheet";
import { Input } from "@/components/ui/input";

/** iOS 页面信息: what the page says and the elements on it, each with what can be done to it. */
export function PageInfoSheet({ page, reading, busy, error, read, click, type, close }: {
  page?: BrowserPage; reading: boolean; busy: boolean; error: string; read?: () => void;
  click?: (ref: string) => void; type?: (ref: string, text: string) => void; close: () => void;
}) {
  const [target, setTarget] = useState<string>();
  const [text, setText] = useState("");
  // References belong to one reading of the page.
  useEffect(() => { setTarget(undefined); setText(""); }, [page]);
  function submit(event: FormEvent) {
    event.preventDefault();
    if (target && text && !busy) type?.(target, text);
  }
  const quiet = "text-[13px] leading-[18px] text-[#676c6c] dark:text-[#adadad]";
  return <DetentSheet title="页面信息" description="当前网页的文字和元素" close={close} closeLabel="关闭页面信息" data-testid="browser-page-info" data-theme="dark">
    <div className="flex flex-col gap-3 px-5 pt-[22px] pb-[max(32px,env(safe-area-inset-bottom))]">
      <h2 className="pe-14 text-[17px] leading-[22px] font-semibold">页面信息</h2>
      {error && <p role="alert" className={quiet}>{error}</p>}
      {reading ? <Loading page /> : !page ? <div className="flex flex-col items-start gap-2">
        {!error && <p className={quiet}>页面已变化，请重新读取。</p>}
        {read && <Button type="button" variant="outline" size="sm" disabled={busy} onClick={read}>读取当前页面</Button>}
      </div> : <>
        {page.title && <p className="text-[15px] leading-5 font-semibold wrap-anywhere">{page.title}</p>}
        {page.text && <details><summary className="cursor-pointer text-[15px] leading-6">页面文本</summary>
          <p className="mt-1.5 text-[13px] leading-[18px] whitespace-pre-wrap wrap-anywhere">{page.text}</p></details>}
        {page.truncated && <p className={quiet}>只显示了部分页面内容。</p>}
        <ul className="flex flex-col gap-3">{page.elements.map((element) => {
          const name = element.name || element.role;
          return <li key={element.ref} className="flex flex-col gap-1.5">
            <p className="text-[15px] leading-5 wrap-anywhere">{name}</p>
            <div className="flex flex-wrap gap-2">
              {click && <Button type="button" variant="outline" size="sm" disabled={busy} aria-label={`点击${name}`} onClick={() => click(element.ref)}>点击</Button>}
              {type && element.role === "textbox" && <Button type="button" variant="outline" size="sm" disabled={busy} aria-expanded={target === element.ref}
                aria-label={`在${name}输入文本`} onClick={() => { setText(""); setTarget(target === element.ref ? undefined : element.ref); }}>输入文本</Button>}
            </div>
            {target === element.ref && <form className="flex gap-2" onSubmit={submit}>
              <Input autoFocus aria-label={`在${name}输入的文本`} enterKeyHint="done" value={text} onChange={(event) => setText(event.target.value)} />
              <Button type="submit" size="sm" className="h-auto" disabled={busy || !text}>输入</Button>
            </form>}
          </li>;
        })}</ul>
      </>}
    </div>
  </DetentSheet>;
}
