package contract

import "fmt"

const GenerateArtifactVideo = "media.generate_video"

func VideoDurationLabel(ms int64) string {
	if ms <= 0 {
		return "时长未知"
	}
	return fmt.Sprintf("时长 %.3f 秒", float64(ms)/1000)
}
