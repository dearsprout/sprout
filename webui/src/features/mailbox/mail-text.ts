/** 助理邮箱的状态文字、时间和地址处理，与 iOS `MailText` 一致。 */
const statuses: Record<string, string> = {
  received: "等待处理", working: "处理中", waiting_approval: "回信待确认", done: "已处理", failed: "处理失败", skipped: "仅收件",
};
const replies: Record<string, string> = {
  pending: "回信待确认", sending: "正在发送", sent: "回信已发送", denied: "你没有同意发送", expired: "确认已超时，回信没有发送",
  revoked: "回信已撤销", failed: "回信发送失败", unknown: "无法确认回信是否送达，请到邮箱的已发送里查看",
};

export const mailStatus = (value: string) => statuses[value] ?? value;
export const replyStatus = (value: string): string | undefined => replies[value];
export const subjectText = (value: string) => value || "（无主题）";
export const joined = (label: string, reason?: string) => reason ? `${label}：${reason}` : label;

/** “今天09:05”、“昨天14:19”、“11月29日04:12”。 */
export function mailStamp(value: string, now = new Date()) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  const time = `${String(date.getHours()).padStart(2, "0")}:${String(date.getMinutes()).padStart(2, "0")}`;
  return dayName(date, now) + time;
}

export function mailDay(value: string, now = new Date()) {
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return "";
  const day = dayName(date, now);
  return day === "今天" || day === "昨天" ? mailStamp(value, now) : day;
}

function dayName(date: Date, now: Date) {
  const yesterday = new Date(now);
  yesterday.setDate(now.getDate() - 1);
  if (date.toDateString() === now.toDateString()) return "今天";
  if (date.toDateString() === yesterday.toDateString()) return "昨天";
  return `${date.getFullYear() === now.getFullYear() ? "" : `${date.getFullYear()}年`}${date.getMonth() + 1}月${date.getDate()}日`;
}

/** 用逗号、分号、空格或换行分开的地址，去掉重复项。 */
export function parseAddresses(text: string) {
  const known = new Set<string>();
  return text.split(/[\s,，;；、]+/).filter((item) => item && !known.has(item.toLowerCase()) && known.add(item.toLowerCase()));
}

export const isAddress = (text: string) => /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(text);

export function ownersProblem(list: string[], own: string) {
  const wrong = list.find((item) => !isAddress(item));
  if (wrong) return `「${wrong}」不是有效的邮箱地址`;
  if (list.some((item) => item.toLowerCase() === own.trim().toLowerCase())) return "你的发信地址不能和助理邮箱相同";
  return list.length ? "" : "请至少保留一个地址";
}
