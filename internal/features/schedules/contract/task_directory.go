package contract

type TaskDirectorySnapshot struct {
	Revision int64  `json:"revision"`
	Tasks    []Task `json:"tasks"`
}

type TaskDirectoryEvent struct {
	Seq       int64  `json:"seq"`
	SessionID string `json:"sessionId"`
	TaskID    string `json:"taskId"`
}
