const view = "habits";
// 宿主状态上限为 128 KiB，按 UTF-8 字节数预留余量。
const fits = state => encodeURIComponent(JSON.stringify(state)).replace(/%../g, "x").length <= 126 * 1024;
const clean = (value, max) => typeof value === "string" && [...value.trim()].length <= max ? value.trim() : null;
const reject = (state, error) => ({state, data: {error}});
const commit = (state, next) => fits(next) ? {state: next, data: {saved: true}, invalidatedQueries: [view]}
  : reject(state, "空间已存满，请先删除一些旧内容。");
const validDay = day => typeof day === "string" && /^\d{4}-\d\d-\d\d$/.test(day) &&
  Number.isFinite(Date.parse(day + "T00:00:00Z")) && new Date(day + "T00:00:00Z").toISOString().slice(0, 10) === day;

return {
  queries: {
    habits: ({state}) => ({habits: state.habits ?? []}),
  },
  actions: {
    add_habit: ({state, now, actionCallId}, args) => {
      const habits = state.habits ?? [], name = clean(args.name, 30);
      if (!name) return reject(state, "习惯名称请写 1 到 30 个字。");
      if (habits.length >= 15) return reject(state, "最多同时坚持 15 个习惯。");
      return commit(state, {...state, habits: [...habits, {id: actionCallId, name, createdAt: now, days: []}]});
    },
    rename_habit: ({state}, args) => {
      const habits = state.habits ?? [], name = clean(args.name, 30);
      if (!name) return reject(state, "习惯名称请写 1 到 30 个字。");
      if (!habits.some(item => item.id === args.id)) return reject(state, "找不到这个习惯，请刷新后重试。");
      return commit(state, {...state, habits: habits.map(item => item.id === args.id ? {...item, name} : item)});
    },
    delete_habit: ({state}, args) => {
      const habits = state.habits ?? [];
      if (!habits.some(item => item.id === args.id)) return reject(state, "找不到这个习惯，请刷新后重试。");
      return commit(state, {...state, habits: habits.filter(item => item.id !== args.id)});
    },
    set_day: ({state, now}, args) => {
      const habits = state.habits ?? [];
      if (!habits.some(item => item.id === args.id)) return reject(state, "找不到这个习惯，请刷新后重试。");
      // 按设备时区换算宿主的当前日期。
      const offset = args.utcOffsetMinutes ?? 0;
      if (!Number.isInteger(offset) || offset < -720 || offset > 840) return reject(state, "请检查设备时区。");
      const limit = new Date(Date.parse(now) + offset * 60000).toISOString().slice(0, 10);
      if (!validDay(args.day) || args.day > limit || typeof args.done !== "boolean") return reject(state, "请选择今天或之前的日期。");
      return commit(state, {...state, habits: habits.map(item => {
        if (item.id !== args.id) return item;
        const days = item.days.filter(day => day !== args.day);
        if (args.done) days.push(args.day);
        return {...item, days: days.sort().slice(-400)};
      })});
    },
  },
};
