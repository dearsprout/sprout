package permission

// Subject carries the effective authority of the caller. Persistence keeps the
// original typed lease for atomic checks when the decision is committed.
type Subject struct {
	BackgroundExec                                    bool
	SessionID, WorkID, Purpose                        string
	Scheduled, Unattended, Websites, Connectors, Exec bool
}
