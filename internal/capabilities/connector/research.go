package connector

// ResearchDefinition describes registration and configured execution plumbing,
// not live account connectivity, granted access or permission to act. In
// particular, DriverConfigured is not an executable/healthy/authorized claim.
// This deliberately excludes account identities, configuration values, paths,
// credentials and Status callbacks from the research projection.
type ResearchDefinition struct {
	ID               string            `json:"id"`
	Name             string            `json:"name"`
	Description      string            `json:"description"`
	Registered       bool              `json:"registered"`
	DriverConfigured bool              `json:"driverConfigured"`
	ExecutionPath    string            `json:"executionPath"`
	Connection       string            `json:"connection"`
	Access           AccessState       `json:"access"`
	Consent          string            `json:"consent"`
	Methods          []ResearchMethod  `json:"methods"`
	Commands         []ResearchCommand `json:"commands"`
}

type ResearchMethod struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Section           string   `json:"section,omitempty"`
	RequiredScopes    []string `json:"requiredScopes"`
	DefaultPermission string   `json:"defaultPermission"`
	ApprovalPolicy    string   `json:"approvalPolicy,omitempty"`
}

// ResearchCommand preserves declared mappings, including explicit unmapped
// commands (empty Method and unknown DefaultPermission). Nothing in this
// descriptor asserts that a configured driver supports a particular command.
type ResearchCommand struct {
	Name              string   `json:"name"`
	Method            string   `json:"method"`
	RequiredScopes    []string `json:"requiredScopes"`
	DefaultPermission string   `json:"defaultPermission"`
}
