package media

import "time"

type Choice struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
}

type Attachment struct {
	Choice       *Choice   `json:"choice,omitempty"`
	ID           string    `json:"id"`
	Path         string    `json:"path"`
	Name         string    `json:"name"`
	MediaType    string    `json:"mediaType"`
	Size         int       `json:"size"`
	ModifiedAt   time.Time `json:"modifiedAt,omitzero"`
	Status       string    `json:"status"`
	HasThumbnail bool      `json:"hasThumbnail,omitempty"`
	DurationMS   int64     `json:"durationMs,omitempty"`
	Width        int       `json:"width,omitempty"`
	Height       int       `json:"height,omitempty"`
}
