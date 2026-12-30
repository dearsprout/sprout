return {
  queries: {
    list_items: ({state}) => {
      const items = state.items ?? [];
      return {items, completed: items.filter((item) => item.done).length};
    },
  },
  actions: {
    add_item: ({state, now, actionCallId}, args) => {
      const title = typeof args.title === "string" ? args.title.trim() : "";
      if (!title || [...title].length > 100) {
        return {data: {error: "请输入 1 到 100 个字符的事项。"}, state};
      }
      const items = state.items ?? [];
      if (items.length >= 200) {
        return {data: {error: "已达到此清单的 200 条上限。"}, state};
      }
      const item = {id: actionCallId, title, done: false, addedAt: now};
      return {
        data: {item},
        state: {...state, items: [item, ...items]},
        invalidatedQueries: ["list_items"],
      };
    },
    set_item_done: ({state}, args) => {
      const items = state.items ?? [];
      if (typeof args.done !== "boolean" || !items.some((item) => item.id === args.id)) {
        return {data: {error: "找不到这条事项，请刷新后重试。"}, state};
      }
      return {
        data: {id: args.id, done: args.done},
        state: {...state, items: items.map((item) =>
          item.id === args.id ? {...item, done: args.done} : item)},
        invalidatedQueries: ["list_items"],
      };
    },
  },
};
