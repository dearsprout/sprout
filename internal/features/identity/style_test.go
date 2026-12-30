package identity

import (
	"testing"

	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
)

func TestStylePreferences(t *testing.T) {
	for _, tc := range []struct{ name, markdown, want string }{
		{"middle", "姓名\n## 风格偏好\n\n 图片用冷色\n### 文章\n短句 \n\n## 近况\n私密", "图片用冷色\n### 文章\n短句"},
		{"last", "## 近况\r\n私密\r\n## 风格偏好  \r\n\t空间用留白  ", "空间用留白"},
		{"higher", "## 风格偏好\n视频用暖色\n# 个人信息\n私密", "视频用暖色"},
		{"missing", "### 风格偏好\n## 风格偏好示例\n私密", ""},
		{"empty", "## 风格偏好\n\t\n## 近况\n私密", ""},
		{"heading only", "## 风格偏好", ""},
		{"template", "## 风格偏好\n\n<!-- 如何填写 -->\n", ""},
		{"example", "<!--\n## 风格偏好\n-->\n~~~\n## 风格偏好\n~~~\n私密", ""},
		{"first only", "## 风格偏好\n<!-- 填写说明 -->\n空间用留白\n## 风格偏好\n其他", "空间用留白"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := identitydata.StylePreferences(tc.markdown); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
