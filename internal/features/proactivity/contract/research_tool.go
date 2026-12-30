package contract

// ResearchTool describes the actual registered action surface. It is never an
// execution grant: endpoint, account, scope, installation and user consent must
// still be checked by the normal user-task path. Reading this inventory does
// not execute a handler, inspect an account or read a skill's private contents.
type ResearchTool struct {
	Name                 string `json:"name"`
	Description          string `json:"description"`
	Effect               string `json:"effect"`
	Availability         string `json:"availability"`
	ApprovalHandler      bool   `json:"approvalHandler,omitempty"`
	ForegroundOnly       bool   `json:"foregroundOnly,omitempty"`
	InstallationRequired bool   `json:"installationRequired,omitempty"`
	BackgroundCallable   bool   `json:"backgroundCallable"`
}
