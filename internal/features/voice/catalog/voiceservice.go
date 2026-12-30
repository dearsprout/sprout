package catalog

type VoiceService interface {
	Preview(id string, provider ...string) (VoicePreviewAudio, error)
	Catalog(provider ...string) VoiceCatalog
	Current(provider ...string) VoiceSelection
	Select(id *string, provider ...string) (VoiceSelection, error)
}
