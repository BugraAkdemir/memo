package models

// The states of voice input on this computer.
const (
	VoiceOff           = "off"
	VoiceEngineMissing = "engine_missing" // there is no whisper-server for this computer
	VoiceDownloading   = "downloading"    // the speech model
	VoiceStarting      = "starting"
	VoiceReady         = "ready"
	VoiceFailed        = "error"
)

// VoiceInputStatus is what a client shows next to the voice input switch.
type VoiceInputStatus struct {
	State   string  `json:"state"`
	Enabled bool    `json:"enabled"`
	Error   string  `json:"error,omitempty"`
	Done    int64   `json:"done,omitempty"`
	Total   int64   `json:"total,omitempty"`
	Percent float64 `json:"percent,omitempty"`
	// ToDownload is what switching it on has to fetch first, 0 when nothing.
	ToDownload int64 `json:"to_download,omitempty"`
}
