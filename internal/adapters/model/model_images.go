package model

import (
	"encoding/base64"
	"errors"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func validateModelImages(ms []llm.Message) error {
	count, size := 0, 0
	for _, m := range ms {
		for _, p := range m.Parts {
			content := []llm.Part{p}
			if t := p.ToolResult; t != nil {
				if m.Role != "tool" || t.CallID == "" {
					return errors.New("invalid tool image owner")
				}
				content = t.Content
			} else if p.Image != nil && m.Role != "user" {
				return errors.New("invalid image owner")
			}
			for _, c := range content {
				if im := c.Image; im != nil {
					ref := media.ModelImage{SHA256: im.SHA256, MediaType: im.MediaType, Width: im.Width, Height: im.Height, Bytes: len(im.Data)}
					if !media.ValidModelImage(ref, im.Data) {
						return errors.New("model image snapshot was not resolved")
					}
					count++
					size += len(im.Data)
				}
			}
		}
	}
	if count > media.MaxContextImages || size > media.MaxContextImageBytes {
		return errors.New("model image context exceeds the supported limit")
	}
	return nil
}
func modelImageURL(img *llm.Image) string {
	return "data:" + img.MediaType + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
}
func multimodal(parts []llm.Part, chat bool) any {
	if len(parts) == 1 && parts[0].Type == "text" {
		return parts[0].Text
	}
	var content []any
	for _, p := range parts {
		switch p.Type {
		case "text":
			kind := "input_text"
			if chat {
				kind = "text"
			}
			content = append(content, map[string]any{"type": kind, "text": p.Text})
		case "image":
			if chat {
				content = append(content, map[string]any{"type": "image_url", "image_url": map[string]string{"url": modelImageURL(p.Image), "detail": "auto"}})
			} else {
				content = append(content, map[string]string{"type": "input_image", "image_url": modelImageURL(p.Image), "detail": "auto"})
			}
		}
	}
	return content
}
