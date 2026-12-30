const view = "collection";
// 宿主状态上限为 128 KiB，按 UTF-8 字节数预留余量。
const fits = state => encodeURIComponent(JSON.stringify(state)).replace(/%../g, "x").length <= 126 * 1024;
const clean = (value, max) => typeof value === "string" && [...value.trim()].length <= max ? value.trim() : null;
const reject = (state, error) => ({state, data: {error}});
const commit = (state, next) => fits(next) ? {state: next, data: {saved: true}, invalidatedQueries: [view]}
  : reject(state, "空间已存满，请先删除一些旧内容。");

const stages = ["want", "doing", "done"];

function parse(args) {
  const title = clean(args.title, 80), creator = clean(args.creator ?? "", 60), note = clean(args.note ?? "", 300);
  if (!title) return {error: "名称请写 1 到 80 个字。"};
  if (creator === null || note === null) return {error: "作者最多 60 个字，短评最多 300 个字。"};
  if (!stages.includes(args.stage)) return {error: "请选择状态。"};
  if (!Number.isInteger(args.rating) || args.rating < 0 || args.rating > 5) return {error: "评分请选 0 到 5 星。"};
  return {item: {title, creator, note, stage: args.stage, rating: args.rating}};
}

return {
  queries: {
    collection: ({state}) => ({items: state.items ?? []}),
  },
  actions: {
    add_item: ({state, now, actionCallId}, args) => {
      const {item, error} = parse(args);
      return error ? reject(state, error)
        : commit(state, {...state, items: [{...item, id: actionCallId, createdAt: now, version: 1}, ...(state.items ?? [])]});
    },
    edit_item: ({state}, args) => {
      const items = state.items ?? [], {item, error} = parse(args);
      if (error) return reject(state, error);
      if (!items.some(old => old.id === args.id && old.version === args.version)) return reject(state, "这一条已更新或删除，请核对后重试。");
      return commit(state, {...state, items: items.map(old => old.id === args.id ? {...old, ...item, version: old.version + 1} : old)});
    },
    delete_item: ({state}, args) => {
      const items = state.items ?? [];
      if (!items.some(old => old.id === args.id && old.version === args.version)) return reject(state, "这一条已更新或删除，请核对后重试。");
      return commit(state, {...state, items: items.filter(old => old.id !== args.id)});
    },
  },
};
