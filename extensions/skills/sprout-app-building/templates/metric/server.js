const view = "metric";
// 宿主状态上限为 128 KiB，按 UTF-8 字节数预留余量。
const fits = state => encodeURIComponent(JSON.stringify(state)).replace(/%../g, "x").length <= 126 * 1024;
const clean = (value, max) => typeof value === "string" && [...value.trim()].length <= max ? value.trim() : null;
const reject = (state, error) => ({state, data: {error}});
const commit = (state, next) => fits(next) ? {state: next, data: {saved: true}, invalidatedQueries: [view]}
  : reject(state, "空间已存满，请先删除一些旧内容。");
const validDay = day => typeof day === "string" && /^\d{4}-\d\d-\d\d$/.test(day) &&
  Number.isFinite(Date.parse(day + "T00:00:00Z")) && new Date(day + "T00:00:00Z").toISOString().slice(0, 10) === day;

const finite = value => typeof value === "number" && Number.isFinite(value) && Math.abs(value) <= 1e9;

return {
  queries: {
    metric: ({state}) => ({
      name: state.name ?? "体重", unit: state.unit ?? "公斤", goal: state.goal ?? null,
      entries: [...(state.entries ?? [])].sort((a, b) => a.day.localeCompare(b.day)),
    }),
  },
  actions: {
    // 每天保留一个值，同一天再次记录会替换原值。
    record_value: ({state, now}, args) => {
      const note = clean(args.note ?? "", 60);
      if (!finite(args.value)) return reject(state, "请填写有效的数值。");
      if (!validDay(args.day)) return reject(state, "请选择有效日期。");
      if (note === null) return reject(state, "备注最多 60 个字。");
      const entries = (state.entries ?? []).filter(item => item.day !== args.day);
      return commit(state, {...state, entries: [...entries, {day: args.day, value: args.value, note, updatedAt: now}]});
    },
    delete_value: ({state}, args) => {
      const entries = state.entries ?? [];
      if (!entries.some(item => item.day === args.day)) return reject(state, "这天的记录已经删除。");
      return commit(state, {...state, entries: entries.filter(item => item.day !== args.day)});
    },
    set_metric: ({state}, args) => {
      const name = clean(args.name, 12), unit = clean(args.unit ?? "", 8);
      if (!name || unit === null) return reject(state, "名称请写 1 到 12 个字，单位最多 8 个字。");
      if (args.goal !== null && !finite(args.goal)) return reject(state, "目标请填写数值，留空表示不设目标。");
      return commit(state, {...state, name, unit, goal: args.goal});
    },
  },
};
