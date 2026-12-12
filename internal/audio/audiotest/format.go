// Package audiotest shares writer-policy expectations across audio/API tests.
package audiotest

// StoredFormat keeps both release configurations testable. Independent tests
// of stored fixtures always exercise WAV and Opus regardless of this policy.
func StoredFormat(writeOpus bool, sampleRate int) (suffix, contentType string) {
	if writeOpus && (sampleRate == 24000 || sampleRate == 48000) {
		return ".mp4", "audio/mp4"
	}
	return ".wav", "audio/wav"
}

func IsContainer(raw []byte, suffix string) bool {
	if suffix == ".mp4" {
		return len(raw) >= 12 && string(raw[4:8]) == "ftyp"
	}
	return len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WAVE"
}
