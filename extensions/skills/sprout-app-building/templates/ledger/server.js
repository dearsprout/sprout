const view = "ledger";
// 宿主状态上限为 128 KiB，按 UTF-8 字节数预留余量。
const fits = state => encodeURIComponent(JSON.stringify(state)).replace(/%../g, "x").length <= 126 * 1024;
const clean = (value, max) => typeof value === "string" && [...value.trim()].length <= max ? value.trim() : null;
const reject = (state, error) => ({state, data: {error}});
const commit = (state, next) => fits(next) ? {state: next, data: {saved: true}, invalidatedQueries: [view]}
  : reject(state, "空间已存满，请先删除一些旧内容。");
const validDay = day => typeof day === "string" && /^\d{4}-\d\d-\d\d$/.test(day) &&
  Number.isFinite(Date.parse(day + "T00:00:00Z")) && new Date(day + "T00:00:00Z").toISOString().slice(0, 10) === day;

const categories = ["餐饮", "交通", "购物", "居家", "娱乐", "其他"];

function parse(args) {
  const note = clean(args.note ?? "", 60);
  if (!Number.isInteger(args.cents) || args.cents < 1 || args.cents > 1e10) return {error: "金额请填 0.01 元以上，最多两位小数。"};
  if (args.kind !== "out" && args.kind !== "in") return {error: "请选择支出或收入。"};
  if (args.kind === "out" && !categories.includes(args.category)) return {error: "请选择分类。"};
  if (!validDay(args.day)) return {error: "请选择有效日期。"};
  if (note === null) return {error: "备注最多 60 个字。"};
  return {entry: {cents: args.cents, kind: args.kind, category: args.kind === "out" ? args.category : "收入", day: args.day, note}};
}

return {
  queries: {
    ledger: ({state}, {month}) => ({
      categories,
      budgetCents: state.budgetCents ?? null,
      entries: (state.entries ?? []).filter(item => item.day.startsWith(month + "-"))
        .sort((a, b) => b.day.localeCompare(a.day) || b.createdAt.localeCompare(a.createdAt)),
    }),
  },
  actions: {
    add_entry: ({state, now, actionCallId}, args) => {
      const {entry, error} = parse(args);
      return error ? reject(state, error)
        : commit(state, {...state, entries: [{...entry, id: actionCallId, createdAt: now, version: 1}, ...(state.entries ?? [])]});
    },
    edit_entry: ({state}, args) => {
      const entries = state.entries ?? [], {entry, error} = parse(args);
      if (error) return reject(state, error);
      if (!entries.some(item => item.id === args.id && item.version === args.version)) return reject(state, "这笔账已更新或删除，请核对后重试。");
      return commit(state, {...state, entries: entries.map(item => item.id === args.id ? {...item, ...entry, version: item.version + 1} : item)});
    },
    delete_entry: ({state}, args) => {
      const entries = state.entries ?? [];
      if (!entries.some(item => item.id === args.id && item.version === args.version)) return reject(state, "这笔账已更新或删除，请核对后重试。");
      return commit(state, {...state, entries: entries.filter(item => item.id !== args.id)});
    },
    set_budget: ({state}, args) => args.cents === null || Number.isInteger(args.cents) && args.cents > 0 && args.cents <= 1e10
      ? commit(state, {...state, budgetCents: args.cents}) : reject(state, "预算请填大于 0 的金额，留空表示不设预算。"),
  },
};
