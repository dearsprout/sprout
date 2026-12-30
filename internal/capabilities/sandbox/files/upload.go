package files

type UploadRecord struct {
	Pipeline        string `json:"pipeline"`
	LocalIdentifier string `json:"local_identifier"`
	Path            string `json:"path"`
	SHA256          string `json:"sha256"`
	Size            int    `json:"size"`
	Status          string `json:"status"`
}
