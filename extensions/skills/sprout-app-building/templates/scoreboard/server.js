const view = "table";
// 宿主状态上限为 128 KiB，按 UTF-8 字节数预留余量。
const fits = state => encodeURIComponent(JSON.stringify(state)).replace(/%../g, "x").length <= 126 * 1024;
const clean = (value, max) => typeof value === "string" && [...value.trim()].length <= max ? value.trim() : null;
const reject = (state, error) => ({state, data: {error}});
const commit = (state, next) => fits(next) ? {state: next, data: {saved: true}, invalidatedQueries: [view]}
  : reject(state, "空间已存满，请先开新的一场。");
const names = state => state.names ?? ["", "", "", ""];

return {
  queries: {
    // rounds 按先后排列，scores 与四个座位一一对应。
    table: ({state}) => ({names: names(state), rounds: state.rounds ?? []}),
  },
  actions: {
    set_names: ({state}, args) => {
      const next = Array.isArray(args.names) && args.names.length === 4 ? args.names.map(name => clean(name, 6)) : [null];
      if (next.includes(null)) return reject(state, "每个名字最多 6 个字。");
      const used = next.filter(Boolean);
      if (new Set(used).size !== used.length) return reject(state, "四个座位的名字不能重复。");
      return commit(state, {...state, names: next});
    },
    add_round: ({state, now, actionCallId}, args) => {
      const scores = args.scores, rounds = state.rounds ?? [];
      if (!Array.isArray(scores) || scores.length !== 4 || !scores.every(score => Number.isInteger(score) && Math.abs(score) <= 99999)) return reject(state, "四家的分数都要填整数。");
      if (scores.every(score => score === 0)) return reject(state, "这一局四家都是 0，请填写输赢。");
      if (scores.reduce((total, score) => total + score, 0) !== 0) return reject(state, "四家分数加起来应为 0，请核对。");
      if (rounds.length >= 300) return reject(state, "这一场已有 300 局，请开新的一场。");
      return commit(state, {...state, rounds: [...rounds, {id: actionCallId, scores, at: now}]});
    },
    delete_round: ({state}, args) => {
      const rounds = state.rounds ?? [];
      if (!rounds.some(round => round.id === args.id)) return reject(state, "找不到这一局，请刷新后重试。");
      return commit(state, {...state, rounds: rounds.filter(round => round.id !== args.id)});
    },
    new_game: ({state}, args) => {
      const rounds = state.rounds ?? [];
      // 核对最后一局，避免清掉别处刚记的分。
      if (!rounds.length || rounds.at(-1).id !== args.lastRoundId) return reject(state, "记录刚有变化，请核对后再开新的一场。");
      return commit(state, {...state, rounds: []});
    },
  },
};
