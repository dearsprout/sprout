package http

import (
	"strings"
	"testing"
)

func TestStickerSpeech(t *testing.T) {
	token := "[[sticker:0123456789abcdef0123456789abcdef]]"
	if len(speechParts(token)) != 0 || strings.Join(speechParts("好"+token+"呀[[sticker:bad]]"), "") != "好呀" {
		t.Fatal("sticker read aloud")
	}
}
