const view = "reading_log";
const reject = (state, error) => ({state, data: {error}});
const commit = (state) => ({state, data: {saved: true}, invalidatedQueries: [view]});

function validDay(day) {
  if (typeof day !== "string" || !/^\d{4}-\d\d-\d\d$/.test(day) || day.startsWith("0000")) return false;
  const date = new Date(day + "T00:00:00Z");
  return Number.isFinite(date.valueOf()) && date.toISOString().slice(0, 10) === day;
}

function change({state, now, actionCallId}, args, mode) {
  const records = [...(state.records ?? [])];
  const index = records.findIndex(item => item.id === args.id);
  if (mode !== "add" && (index < 0 || records[index].version !== args.version)) {
    return reject(state, "这条记录已更新或删除，请核对列表后重新操作。");
  }
  if (mode === "delete") {
    records.splice(index, 1);
  } else {
    const story = typeof args.story === "string" ? args.story.trim() : "";
    if (!story || [...story].length > 200 || /[\x00-\x1f\x7f-\x9f]/.test(story)) {
      return reject(state, "篇名需为 1 到 200 个字符，不能包含控制字符。");
    }
    if (!Number.isInteger(args.minutes) || args.minutes < 1 || args.minutes > 1440) {
      return reject(state, "请填写 1 到 1440 之间的整数分钟。");
    }
    if (!validDay(args.date)) return reject(state, "请选择有效日期。");
    const fields = {story, minutes: args.minutes, date: args.date};
    for (const [key, max] of [["place", 200], ["quote", 500]]) {
      const text = args[key] ?? "";
      if (typeof text !== "string" || [...text].length > max) {
        return reject(state, "阅读位置限 200 字，摘句限 500 字。");
      }
      fields[key] = text.trim();
    }
    if (mode === "add") {
      records.unshift({...fields, id: actionCallId, createdAt: now, version: 1});
    } else {
      records[index] = {...records[index], ...fields, version: args.version + 1};
    }
  }
  const next = {...state, records};
  // Leave room for the summary in the host's 128 KiB query result.
  if (encodeURIComponent(JSON.stringify(next)).replace(/%../g, "x").length > 127 * 1024) {
    return reject(state, "存储空间已满，请缩短篇名或整理已有记录。");
  }
  return commit(next);
}

return {
  queries: {
    reading_log: ({state}) => {
      const records = [...(state.records ?? [])].sort((a, b) => b.date.localeCompare(a.date));
      return {
        records, goalSessions: state.goalSessions ?? 8, completedSessions: records.length,
        totalMinutes: records.reduce((total, item) => total + item.minutes, 0),
      };
    },
  },
  actions: {
    add_record: (ctx, args) => change(ctx, args, "add"),
    edit_record: (ctx, args) => change(ctx, args, "edit"),
    delete_record: (ctx, args) => change(ctx, args, "delete"),
    set_goal: ({state}, {goalSessions}) => Number.isInteger(goalSessions) && goalSessions >= 1 && goalSessions <= 365
      ? commit({...state, goalSessions}) : reject(state, "目标需为 1 到 365 之间的整数。"),
  },
};
