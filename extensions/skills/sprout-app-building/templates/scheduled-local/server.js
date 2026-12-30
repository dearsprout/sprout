const recordsQuery = "list_records";

return {
  queries: {
    [recordsQuery]: ({state}) => ({
      pending: state.pending ?? [],
      records: state.records ?? [],
      lastSyncedAt: state.lastSyncedAt ?? null,
    }),
  },
  actions: {
    record_entry: ({state, now, actionCallId}, args) => {
      const title = typeof args.title === "string" ? args.title.trim() : "";
      if (!title || [...title].length > 80) {
        return {data: {error: "请输入 1 到 80 个字符的资料名称。"}, state};
      }
      const pending = state.pending ?? [];
      if (pending.length + (state.records?.length ?? 0) >= 100) {
        return {data: {error: "此清单已保存 100 条资料，达到示例上限。"}, state};
      }
      const entry = {id: actionCallId, title, createdAt: now};
      return {
        data: {id: entry.id},
        state: {...state, pending: [entry, ...pending]},
        invalidatedQueries: [recordsQuery],
      };
    },
    sync_records: ({state, now}) => {
      const pending = state.pending ?? [];
      if (!pending.length) return {data: {synced: 0}, state};
      return {
        data: {synced: pending.length},
        state: {...state, pending: [], records: [...pending, ...(state.records ?? [])], lastSyncedAt: now},
        invalidatedQueries: [recordsQuery],
      };
    },
  },
};
