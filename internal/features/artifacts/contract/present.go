package contract

import "fmt"

const (
	Present        = "artifact.present"
	GenerateSpeech = "media.generate_speech"
)

type Receipt struct {
	Size      int    `json:"size"`
	ID        string `json:"artifact_id"`
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
}

func Result(item Artifact) Receipt {
	return Receipt{ID: item.ID, Name: item.Name, MediaType: item.MediaType, Size: item.Size}
}

func CardKind(mediaType string) string {
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return "image"
	case VideoMediaType:
		return "video"
	case "audio/mpeg", "audio/mp4", "audio/wav":
		return "audio"
	default:
		return "file"
	}
}

func Label(a Artifact) string {
	switch CardKind(a.MediaType) {
	case "image":
		return "[图片] " + a.Name
	case "video":
		return "[视频] " + a.Name
	case "audio":
		return "[音频] " + a.Name
	default:
		return "[文件] " + a.Name
	}
}

// Generated media retains the existing metadata in its tool result.
type Generated struct {
	Artifact
	ArtifactID string `json:"artifact_id"`
}

func GeneratedResult(a Artifact) Generated {
	return Generated{Artifact: a, ArtifactID: a.ID}
}

func AudioLabel(a Artifact) string {
	return fmt.Sprintf("[音频 %q，%s，ID %s]", a.Name, a.MediaType, a.ID)
}
