// Package opus wraps the reference libopus codec. Containers live in package audio.
package opus

/*
#cgo LDFLAGS: -lopus -lm
#include <opus/opus.h>

static int configure(OpusEncoder *encoder, int bitrate, int complexity) {
    int result;
    if ((result = opus_encoder_ctl(encoder, OPUS_SET_BITRATE(bitrate))) != OPUS_OK) return result;
    if ((result = opus_encoder_ctl(encoder, OPUS_SET_VBR(1))) != OPUS_OK) return result;
    if ((result = opus_encoder_ctl(encoder, OPUS_SET_COMPLEXITY(complexity))) != OPUS_OK) return result;
    return opus_encoder_ctl(encoder, OPUS_SET_SIGNAL(OPUS_SIGNAL_VOICE));
}
static int lookahead(OpusEncoder *encoder, int *samples) {
    return opus_encoder_ctl(encoder, OPUS_GET_LOOKAHEAD(samples));
}
*/
import "C"

import (
	"context"
	"encoding/binary"
	"fmt"
	"unsafe"

	"github.com/AntSan813/rill/internal/providers"
)

const MaxPCMBytes = 128 << 20
const MaxPacketBytes = 1275
const PacketSamples48k = 960 // 20 ms

type Settings struct {
	BitrateBPS int
	Complexity int
}

// SpeechSettings is 32 kbps VBR, using the audio application and voice hint.
func SpeechSettings() Settings { return Settings{BitrateBPS: 32000, Complexity: 10} }

func SupportsRate(rate int) bool {
	return rate == 8000 || rate == 12000 || rate == 16000 || rate == 24000 || rate == 48000
}

func codecError(operation string, code C.int) error {
	return fmt.Errorf("opus %s: %s", operation, C.GoString(C.opus_strerror(code)))
}

func Encode(pcm providers.Audio, settings Settings) ([][]byte, int, error) {
	return EncodeContext(context.Background(), pcm, settings)
}

// EncodeContext returns 20 ms packets and a pre-skip in 48 kHz samples. Zero
// padding flushes the encoder delay as well as the final partial input frame.
func EncodeContext(ctx context.Context, pcm providers.Audio, settings Settings) ([][]byte, int, error) {
	if !SupportsRate(pcm.SampleRate) || pcm.Channels < 1 || pcm.Channels > 2 || len(pcm.PCM) == 0 || len(pcm.PCM) > MaxPCMBytes || len(pcm.PCM)%(2*pcm.Channels) != 0 {
		return nil, 0, fmt.Errorf("invalid Opus PCM input")
	}
	if settings.BitrateBPS < 6000 || settings.BitrateBPS > 256000 || settings.Complexity < 0 || settings.Complexity > 10 {
		return nil, 0, fmt.Errorf("invalid Opus encoder settings")
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	var code C.int
	encoder := C.opus_encoder_create(C.opus_int32(pcm.SampleRate), C.int(pcm.Channels), C.OPUS_APPLICATION_AUDIO, &code)
	if code != C.OPUS_OK || encoder == nil {
		return nil, 0, codecError("create encoder", code)
	}
	defer C.opus_encoder_destroy(encoder)
	if code = C.configure(encoder, C.int(settings.BitrateBPS), C.int(settings.Complexity)); code != C.OPUS_OK {
		return nil, 0, codecError("configure", code)
	}
	var delay C.int
	if code = C.lookahead(encoder, &delay); code != C.OPUS_OK {
		return nil, 0, codecError("lookahead", code)
	}
	frameSize := pcm.SampleRate / 50
	samples := len(pcm.PCM) / (2 * pcm.Channels)
	count := (samples + int(delay) + frameSize - 1) / frameSize
	packets := make([][]byte, 0, count)
	frame := make([]C.opus_int16, frameSize*pcm.Channels)
	packet := make([]byte, MaxPacketBytes)
	for index := range count {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		clear(frame)
		first := index * len(frame)
		for j := 0; j < len(frame) && (first+j)*2 < len(pcm.PCM); j++ {
			frame[j] = C.opus_int16(int16(binary.LittleEndian.Uint16(pcm.PCM[(first+j)*2:])))
		}
		n := C.opus_encode(encoder, &frame[0], C.int(frameSize), (*C.uchar)(unsafe.Pointer(&packet[0])), C.opus_int32(len(packet)))
		if n < 0 {
			return nil, 0, codecError("encode", C.int(n))
		}
		packets = append(packets, append([]byte(nil), packet[:int(n)]...))
	}
	return packets, int(delay) * (48000 / pcm.SampleRate), nil
}

// PacketSamples validates a packet and reports its duration on the 48 kHz clock.
func PacketSamples(packet []byte) int {
	if len(packet) == 0 || len(packet) > MaxPacketBytes {
		return -1
	}
	return int(C.opus_packet_get_nb_samples((*C.uchar)(unsafe.Pointer(&packet[0])), C.opus_int32(len(packet)), 48000))
}

// Decode trims both encoder delay and end padding. samples counts the original
// PCM frames at rate; preSkip always uses the container's 48 kHz clock.
func Decode(packets [][]byte, rate, channels, preSkip, samples int) (providers.Audio, error) {
	bad := func() (providers.Audio, error) { return providers.Audio{}, fmt.Errorf("invalid Opus recording") }
	if !SupportsRate(rate) || channels < 1 || channels > 2 || samples <= 0 || samples > MaxPCMBytes/(2*channels) || preSkip < 0 || preSkip > 65535 || preSkip%(48000/rate) != 0 {
		return bad()
	}
	frameSize, skip := rate/50, preSkip/(48000/rate)
	if len(packets) != (samples+skip+frameSize-1)/frameSize {
		return bad()
	}
	var code C.int
	decoder := C.opus_decoder_create(C.opus_int32(rate), C.int(channels), &code)
	if code != C.OPUS_OK || decoder == nil {
		return providers.Audio{}, codecError("create decoder", code)
	}
	defer C.opus_decoder_destroy(decoder)
	pcm := make([]byte, samples*channels*2)
	frame := make([]C.opus_int16, frameSize*channels)
	for index, packet := range packets {
		if PacketSamples(packet) != PacketSamples48k {
			return bad()
		}
		n := C.opus_decode(decoder, (*C.uchar)(unsafe.Pointer(&packet[0])), C.opus_int32(len(packet)), &frame[0], C.int(frameSize), 0)
		if n != C.int(frameSize) {
			return providers.Audio{}, fmt.Errorf("opus decode: invalid 20 ms packet (%d)", n)
		}
		from := max(0, skip-index*frameSize)
		to := min(frameSize, samples+skip-index*frameSize)
		for j := from; j < to; j++ {
			out := (index*frameSize + j - skip) * channels * 2
			for channel := range channels {
				binary.LittleEndian.PutUint16(pcm[out+channel*2:], uint16(frame[j*channels+channel]))
			}
		}
	}
	return providers.Audio{PCM: pcm, SampleRate: rate, Channels: channels}, nil
}
