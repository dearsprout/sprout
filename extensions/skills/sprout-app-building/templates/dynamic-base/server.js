return {
  queries: {
    list_notes: ({state}) => ({notes: state.notes ?? []}),
  },
  actions: {
    add_note: ({state, now, actionCallId}, args) => {
      const text = typeof args.text === "string" ? args.text.trim() : "";
      if (!text || text.length > 500) return {state, data: {error: "请输入 1 到 500 个字符。"}};
      const notes = state.notes ?? [];
      if (notes.length >= 100) return {state, data: {error: "已达到 100 条记录的上限。"}};
      const note = {id: actionCallId, text, createdAt: now};
      return {state: {...state, notes: [note, ...notes]}, data: {id: note.id}, invalidatedQueries: ["list_notes"]};
    },
  },
};
