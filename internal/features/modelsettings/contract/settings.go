package contract

import (
	"encoding/json"
	"errors"
)

type Role string

const (
	Main       Role = "main"
	Background Role = "background"
	Summary    Role = "summary"
	Browser    Role = "browser"
	Speech     Role = "speech"
	Call       Role = "call"
	Synthesis  Role = "synthesis"
	Image      Role = "image"
	Video      Role = "video"
)

// A present field must be an array, including when it is empty.
type ModelNames []string

func (m *ModelNames) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return errors.New("models must be an array")
	}
	return json.Unmarshal(raw, (*[]string)(m))
}

type NewAccount struct {
	VendorID string     `json:"vendorId"`
	APIKey   string     `json:"apiKey"`
	Name     string     `json:"name"`
	BaseURL  string     `json:"baseUrl"`
	Protocol string     `json:"protocol"`
	Models   ModelNames `json:"models,omitempty"`
}

var ErrInUse = errors.New("账号正在使用")

var ErrListUnsupported = errors.New("该提供商不支持列出模型")

var ErrDirectoryUnavailable = errors.New("模型目录查询失败，请刷新后重试，或选择内置模型和当前使用的模型")
