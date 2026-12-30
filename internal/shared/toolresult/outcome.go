package toolresult

type Outcome string

const (
	ToolCompleted     Outcome = "completed"
	ToolFailed        Outcome = "failed"
	ToolUnknown       Outcome = "unknown"
	ToolNotDispatched Outcome = "not_dispatched"
)
