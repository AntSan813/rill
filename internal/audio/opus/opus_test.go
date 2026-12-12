package opus

import (
	"context"
	"encoding/binary"
	"math"
	"reflect"
	"testing"

	"github.com/AntSan813/rill/internal/providers"
)

func TestReferenceCodecRoundTripAndDeterminism(t *testing.T) {
	for _, rate := range []int{8000, 12000, 16000, 24000, 48000} {
		for _, channels := range []int{1, 2} {
			for _, samples := range []int{1, rate / 50, rate + 17} {
				pcm := providers.Audio{SampleRate: rate, Channels: channels, PCM: make([]byte, samples*channels*2)}
				for i := 0; i < samples*channels; i++ {
					binary.LittleEndian.PutUint16(pcm.PCM[i*2:], uint16(int16(8000*math.Sin(float64(i)*0.13))))
				}
				packets, preSkip, err := Encode(pcm, SpeechSettings())
				if err != nil {
					t.Fatal(err)
				}
				again, againSkip, err := Encode(pcm, SpeechSettings())
				if err != nil || preSkip != againSkip || !reflect.DeepEqual(packets, again) {
					t.Fatalf("nondeterministic encoding: rate=%d channels=%d samples=%d: %v", rate, channels, samples, err)
				}
				decoded, err := Decode(packets, rate, channels, preSkip, samples)
				if err != nil || len(decoded.PCM) != len(pcm.PCM) || decoded.SampleRate != rate || decoded.Channels != channels {
					t.Fatalf("trimmed decode: rate=%d channels=%d samples=%d: %v (bytes %d)", rate, channels, samples, err, len(decoded.PCM))
				}
			}
		}
	}
}

func TestCodecRejectsInvalidInputsAndCanceledEncode(t *testing.T) {
	for _, part := range []providers.Audio{
		{}, {PCM: []byte{0, 0}, SampleRate: 44100, Channels: 1},
		{PCM: []byte{0}, SampleRate: 24000, Channels: 1},
		{PCM: []byte{0, 0}, SampleRate: 24000, Channels: 3},
	} {
		if _, _, err := Encode(part, SpeechSettings()); err == nil {
			t.Fatal("invalid PCM encoded")
		}
	}
	part := providers.Audio{PCM: make([]byte, 960), SampleRate: 24000, Channels: 1}
	if _, _, err := Encode(part, Settings{}); err == nil {
		t.Fatal("invalid settings encoded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := EncodeContext(ctx, part, SpeechSettings()); err != context.Canceled {
		t.Fatalf("cancellation lost: %v", err)
	}
	packets, preSkip, err := Encode(part, SpeechSettings())
	if err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []struct{ rate, channels, skip, samples int }{
		{44100, 1, preSkip, 480}, {24000, 0, preSkip, 480},
		{24000, 1, -1, 480}, {24000, 1, preSkip, 0},
		{24000, 1, preSkip, MaxPCMBytes}, {24000, 1, preSkip + 1, 480},
	} {
		if _, err := Decode(packets, invalid.rate, invalid.channels, invalid.skip, invalid.samples); err == nil {
			t.Fatalf("invalid decode accepted: %+v", invalid)
		}
	}
	packets[0] = []byte{0xff}
	if _, err := Decode(packets, 24000, 1, preSkip, 480); err == nil {
		t.Fatal("corrupt packet decoded")
	}
}
