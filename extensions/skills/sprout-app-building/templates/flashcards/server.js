const view = "deck";
// 宿主状态上限为 128 KiB，按 UTF-8 字节数预留余量。
const fits = state => encodeURIComponent(JSON.stringify(state)).replace(/%../g, "x").length <= 126 * 1024;
const clean = (value, max) => typeof value === "string" && [...value.trim()].length <= max ? value.trim() : null;
const reject = (state, error) => ({state, data: {error}});
const commit = (state, next) => fits(next) ? {state: next, data: {saved: true}, invalidatedQueries: [view]}
  : reject(state, "空间已存满，请先删除一些旧内容。");
const validDay = day => typeof day === "string" && /^\d{4}-\d\d-\d\d$/.test(day) &&
  Number.isFinite(Date.parse(day + "T00:00:00Z")) && new Date(day + "T00:00:00Z").toISOString().slice(0, 10) === day;

// 答对后间隔逐级拉长，忘记时回到当天。单位为天。
const intervals = [0, 1, 3, 7, 14, 30, 60];

return {
  queries: {
    deck: ({state}) => ({cards: state.cards ?? []}),
  },
  actions: {
    add_card: ({state, now, actionCallId}, args) => {
      const front = clean(args.front, 120), back = clean(args.back, 400);
      if (!front || !back) return reject(state, "正面写 1 到 120 个字，背面写 1 到 400 个字。");
      if (!validDay(args.day)) return reject(state, "请选择有效日期。");
      return commit(state, {...state, cards: [...(state.cards ?? []), {id: actionCallId, front, back, level: 0, due: args.day, reviews: 0, createdAt: now}]});
    },
    edit_card: ({state}, args) => {
      const cards = state.cards ?? [], front = clean(args.front, 120), back = clean(args.back, 400);
      if (!front || !back) return reject(state, "正面写 1 到 120 个字，背面写 1 到 400 个字。");
      if (!cards.some(card => card.id === args.id)) return reject(state, "找不到这张卡片，请刷新后重试。");
      return commit(state, {...state, cards: cards.map(card => card.id === args.id ? {...card, front, back} : card)});
    },
    delete_card: ({state}, args) => {
      const cards = state.cards ?? [];
      if (!cards.some(card => card.id === args.id)) return reject(state, "找不到这张卡片，请刷新后重试。");
      return commit(state, {...state, cards: cards.filter(card => card.id !== args.id)});
    },
    review_card: ({state}, args) => {
      const cards = state.cards ?? [], card = cards.find(item => item.id === args.id);
      if (!card || card.reviews !== args.reviews) return reject(state, "这张卡片已在别处复习过。");
      if (!validDay(args.day) || typeof args.known !== "boolean") return reject(state, "请重新选择复习结果。");
      const level = args.known ? Math.min(card.level + 1, intervals.length - 1) : 0;
      const due = new Date(Date.parse(args.day + "T00:00:00Z") + intervals[level] * 864e5).toISOString().slice(0, 10);
      // 移到末尾，让忘记的卡片在本轮稍后再出现。
      return commit(state, {...state, cards: [...cards.filter(item => item.id !== args.id), {...card, level, due, reviews: card.reviews + 1}]});
    },
  },
};
