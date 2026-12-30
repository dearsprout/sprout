package http

// Files and upload receipts also have private, persisted representations.
type FileEntry struct {
	ModifiedNS int64  `json:"-"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"`
	Size       int64  `json:"size"`
	ModifiedMS int64  `json:"modifiedAtMs"`
	ReadOnly   bool   `json:"readOnly"`
	Version    string `json:"version,omitempty"`
	Error      string `json:"error,omitempty"`
}

type FileReadResult struct {
	Path       string  `json:"path"`
	Offset     int64   `json:"offset"`
	Len        int64   `json:"len"`
	EOF        bool    `json:"eof"`
	DataBase64 string  `json:"dataBase64"`
	Text       *string `json:"text,omitempty"`
	Version    string  `json:"version,omitempty"`
	Error      string  `json:"error,omitempty"`
}

type FileWriteRequest struct {
	Path         string  `json:"path"`
	Text         *string `json:"text"`
	DataBase64   *string `json:"dataBase64"`
	Overwrite    bool    `json:"overwrite"`
	Append       bool    `json:"append"`
	CreateParent bool    `json:"createParent"`
	Version      string  `json:"version"`
}

type FileWriteResult struct {
	Path         string `json:"path"`
	BytesWritten int    `json:"bytesWritten"`
	Append       bool   `json:"append"`
	Version      string `json:"version,omitempty"`
}

type FileUploadRecord struct {
	Pipeline        string `json:"pipeline"`
	LocalIdentifier string `json:"localIdentifier"`
	Path            string `json:"path"`
	SHA256          string `json:"sha256"`
	Size            int    `json:"size"`
	Status          string `json:"status"`
}
type FilePage struct {
	Path       string      `json:"path,omitempty"`
	Entries    []FileEntry `json:"entries"`
	NextCursor string      `json:"nextCursor,omitempty"`
}
