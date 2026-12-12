package providers

import (
	"encoding/binary"
	"fmt"
)

// DecodeWAV accepts bounded RIFF files containing signed 16-bit PCM, including
// optional metadata chunks. Other codecs and truncated containers are rejected.
func DecodeWAV(raw []byte) (Audio, error) {
	bad := func() (Audio, error) { return Audio{}, fmt.Errorf("provider returned an invalid 16-bit PCM WAV") }
	if len(raw) < 12 || len(raw) > 48<<20 || string(raw[:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		return bad()
	}
	end := uint64(binary.LittleEndian.Uint32(raw[4:8])) + 8
	if end != uint64(len(raw)) {
		return bad()
	}
	var result Audio
	var format, data bool
	for offset := 12; offset < len(raw); {
		if offset+8 > len(raw) {
			return bad()
		}
		name := string(raw[offset : offset+4])
		size := uint64(binary.LittleEndian.Uint32(raw[offset+4 : offset+8]))
		start := offset + 8
		next := uint64(start) + size
		if next > uint64(len(raw)) {
			return bad()
		}
		chunk := raw[start:int(next)]
		switch name {
		case "fmt ":
			if format || len(chunk) < 16 || binary.LittleEndian.Uint16(chunk[:2]) != 1 || binary.LittleEndian.Uint16(chunk[14:16]) != 16 {
				return bad()
			}
			result.Channels = int(binary.LittleEndian.Uint16(chunk[2:4]))
			result.SampleRate = int(binary.LittleEndian.Uint32(chunk[4:8]))
			if result.Channels < 1 || result.Channels > 2 || result.SampleRate < 8000 || result.SampleRate > 96000 || int(binary.LittleEndian.Uint16(chunk[12:14])) != result.Channels*2 || int(binary.LittleEndian.Uint32(chunk[8:12])) != result.SampleRate*result.Channels*2 {
				return bad()
			}
			format = true
		case "data":
			if data || len(chunk) == 0 {
				return bad()
			}
			result.PCM = append([]byte{}, chunk...)
			data = true
		}
		next += size % 2
		if next > uint64(len(raw)) {
			return bad()
		}
		offset = int(next)
	}
	if !format || !data || len(result.PCM)%(result.Channels*2) != 0 {
		return bad()
	}
	return result, nil
}
