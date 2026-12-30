const view = "board";
// 宿主状态上限为 128 KiB，按 UTF-8 字节数预留余量。
const fits = state => encodeURIComponent(JSON.stringify(state)).replace(/%../g, "x").length <= 126 * 1024;
const clean = (value, max) => typeof value === "string" && [...value.trim()].length <= max ? value.trim() : null;
const reject = (state, error) => ({state, data: {error}});
const commit = (state, next) => fits(next) ? {state: next, data: {saved: true}, invalidatedQueries: [view]}
  : reject(state, "空间已存满，请先删除一些旧内容。");
const validDay = day => typeof day === "string" && /^\d{4}-\d\d-\d\d$/.test(day) &&
  Number.isFinite(Date.parse(day + "T00:00:00Z")) && new Date(day + "T00:00:00Z").toISOString().slice(0, 10) === day;

const stages = ["todo", "doing", "done"];

function parse(args) {
  const title = clean(args.title, 80), note = clean(args.note ?? "", 300);
  if (!title) return {error: "任务名称请写 1 到 80 个字。"};
  if (note === null) return {error: "说明最多 300 个字。"};
  if (!stages.includes(args.stage)) return {error: "请选择所处阶段。"};
  if (args.due && !validDay(args.due)) return {error: "请选择有效的截止日期。"};
  return {task: {title, note, stage: args.stage, due: args.due || ""}};
}

return {
  queries: {
    board: ({state}) => ({tasks: state.tasks ?? []}),
  },
  actions: {
    add_task: ({state, now, actionCallId}, args) => {
      const {task, error} = parse(args);
      return error ? reject(state, error)
        : commit(state, {...state, tasks: [...(state.tasks ?? []), {...task, id: actionCallId, createdAt: now, version: 1}]});
    },
    edit_task: ({state}, args) => {
      const tasks = state.tasks ?? [], {task, error} = parse(args);
      if (error) return reject(state, error);
      if (!tasks.some(old => old.id === args.id && old.version === args.version)) return reject(state, "这项任务已更新或删除，请核对后重试。");
      return commit(state, {...state, tasks: tasks.map(old => old.id === args.id ? {...old, ...task, version: old.version + 1} : old)});
    },
    delete_task: ({state}, args) => {
      const tasks = state.tasks ?? [];
      if (!tasks.some(old => old.id === args.id && old.version === args.version)) return reject(state, "这项任务已更新或删除，请核对后重试。");
      return commit(state, {...state, tasks: tasks.filter(old => old.id !== args.id)});
    },
  },
};
