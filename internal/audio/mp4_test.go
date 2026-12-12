package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/audio/opus"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func encodedFixture(t testing.TB, part providers.Audio) ([]byte, opusMP4) {
	t.Helper()
	packets, skip, err := opus.Encode(part, opus.SpeechSettings())
	if err != nil {
		t.Fatal(err)
	}
	samples := len(part.PCM) / (part.Channels * 2) * (48000 / part.SampleRate)
	raw, err := muxOpusMP4(packets, part.SampleRate, part.Channels, skip, samples)
	if err != nil {
		t.Fatal(err)
	}
	return raw, opusMP4{packets, part.SampleRate, part.Channels, skip, samples}
}

func TestOpusEncodeMuxParseDecodeExactTimeline(t *testing.T) {
	for _, rate := range []int{24000, 48000} {
		for _, samples := range []int{1, rate / 50, rate + 17} {
			part := record(rate, voice(float64(samples)/float64(rate), 220, low))
			raw, want := encodedFixture(t, part)
			got, err := demuxOpusMP4(raw)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("mux/demux lost codec data: %v", err)
			}
			decoded, err := opus.Decode(got.Packets, got.InputRate, got.Channels, got.PreSkip, got.Samples48k/(48000/rate))
			if err != nil || len(decoded.PCM) != len(part.PCM) {
				t.Fatalf("decode length %d != input %d: %v", len(decoded.PCM), len(part.PCM), err)
			}
			moov, _ := mp4Child(raw, "moov")
			mdhd, _ := mp4Child(moov, "trak", "mdia", "mdhd")
			elst, _ := mp4Child(moov, "trak", "edts", "elst")
			mvhd, _ := mp4Child(moov, "mvhd")
			if mp4BE.Uint32(mdhd[12:]) != 48000 || mp4BE.Uint32(mvhd[12:]) != 48000 || int(mp4BE.Uint32(mdhd[16:]))-got.PreSkip != want.Samples48k || int(mp4BE.Uint32(elst[8:])) != want.Samples48k || int(mp4BE.Uint32(elst[12:])) != got.PreSkip || int(mp4BE.Uint32(mvhd[16:])) != want.Samples48k {
				t.Fatal("media/edit duration disagrees with original PCM samples")
			}
		}
	}
}

func TestOpusMP4RejectsTruncationForeignTablesAndOversize(t *testing.T) {
	raw, _ := encodedFixture(t, record(24000, voice(0.3, 220, low)))
	for n := range len(raw) {
		if _, err := demuxOpusMP4(raw[:n]); err == nil {
			t.Fatalf("accepted truncation at %d", n)
		}
	}
	for _, name := range []string{"ftyp", "mvhd", "tkhd", "elst", "mdhd", "stsd", "dOps", "stts", "stsc", "stco", "stsz", "sgpd", "sbgp"} {
		bad := append([]byte(nil), raw...)
		at := bytes.Index(bad, []byte(name))
		bad[at+4] ^= 0x80
		if _, err := demuxOpusMP4(bad); err == nil {
			t.Fatalf("accepted corrupt %s", name)
		}
	}
	for _, bad := range [][]byte{append(append([]byte(nil), raw...), 0), mp4Box("ftyp", []byte("mp42")), make([]byte, opus.MaxPCMBytes+1), {0xff, 0xff, 0xff, 0xff, 'f', 't', 'y', 'p'}} {
		if _, err := demuxOpusMP4(bad); err == nil {
			t.Fatal("accepted oversized or foreign MP4")
		}
	}
	// A forged sample-count must fail before a huge packet-slice allocation.
	bad := append([]byte(nil), raw...)
	at := bytes.Index(bad, []byte("stsz"))
	mp4BE.PutUint32(bad[at+12:], math.MaxUint32)
	if _, err := demuxOpusMP4(bad); err == nil {
		t.Fatal("accepted huge sample table")
	}
}

func TestOpusMP4WithFFprobe(t *testing.T) {
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe is an optional development validation")
	}
	// A duration not aligned to either a millisecond or an encoder frame also
	// detects accidental use of the common 1000 Hz movie clock.
	part := record(24000, voice(float64(24017)/24000, 220, low))
	raw, _ := encodedFixture(t, part)
	path := filepath.Join(t.TempDir(), "fixture.mp4")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_name,start_time,duration:format=duration", "-of", "json", path).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe rejected output: %v %s", err, out)
	}
	var got struct {
		Streams []struct {
			Codec    string `json:"codec_name"`
			Start    string `json:"start_time"`
			Duration string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &got); err != nil || len(got.Streams) != 1 {
		t.Fatalf("ffprobe response: %s (%v)", out, err)
	}
	want := fmt.Sprintf("%.6f", float64(len(part.PCM))/48000)
	if got.Streams[0].Codec != "opus" || got.Streams[0].Start != "0.000000" || got.Streams[0].Duration != want || got.Format.Duration != want {
		t.Fatalf("ffprobe timeline: %s; want %s", out, want)
	}
}

func TestOpusVoiceMapStaysOnPCMTime(t *testing.T) {
	part := record(24000, voice(3, 150, low), pause(0.2), voice(4, 260, high), pause(0.2), voice(2, 150, low))
	// A predefined syllabic energy envelope: 30 ms attack, 140 ms sustain,
	// 50 ms release and 30 ms quiet. Retain the original two timbres/pitches.
	// Unlike stationary harmonic tones, this exercises speech-like energy
	// changes. The strict per-frame tolerance is not an all-waveform guarantee.
	for n := 0; n < len(part.PCM)/2; n++ {
		phase := float64(n%6000) / 24000
		gain := 0.0
		switch {
		case phase < 0.03:
			gain = (1 - math.Cos(math.Pi*phase/0.03)) / 2
		case phase < 0.17:
			gain = 1
		case phase < 0.22:
			gain = (1 + math.Cos(math.Pi*(phase-0.17)/0.05)) / 2
		}
		sample := int16(binary.LittleEndian.Uint16(part.PCM[n*2:]))
		binary.LittleEndian.PutUint16(part.PCM[n*2:], uint16(int16(float64(sample)*gain)))
	}
	turns := []domain.Turn{{HostID: "mara", Text: strings.Repeat("a", 30)}, {HostID: "jules", Text: strings.Repeat("b", 40)}, {HostID: "mara", Text: strings.Repeat("c", 20)}}
	_, value := encodedFixture(t, part)
	decoded, err := opus.Decode(value.Packets, value.InputRate, value.Channels, value.PreSkip, len(part.PCM)/2)
	if err != nil {
		t.Fatal(err)
	}
	want, got := MapVoices(part, turns), MapVoices(decoded, turns)
	if len(want.Levels) != len(got.Levels) || len(want.Turns) != len(got.Turns) {
		t.Fatal("voice-map extent changed")
	}
	for i, level := range got.Levels {
		if math.Abs(float64(level-want.Levels[i])) > 3 {
			t.Fatalf("frame %d loudness drift: %d -> %d", i, want.Levels[i], level)
		}
	}
	for i, turn := range got.Turns {
		if turn.HostID != want.Turns[i].HostID || math.Abs(turn.Start-want.Turns[i].Start) > 0.1 || math.Abs(turn.End-want.Turns[i].End) > 0.1 {
			t.Fatalf("turn %d drift: %+v -> %+v", i, want.Turns[i], turn)
		}
	}
}

func TestOpusStationaryToneTimingAndLoudnessCharacterization(t *testing.T) {
	// Keep this originally measured signal visible: a stationary harmonic
	// waveform can differ more in loudness than the speech-envelope fixture.
	// Such lossy gain changes must not be mistaken for timeline displacement.
	part := record(24000, voice(3, 150, low), pause(0.2), voice(4, 260, high), pause(0.2), voice(2, 150, low))
	turns := []domain.Turn{{HostID: "mara", Text: strings.Repeat("a", 30)}, {HostID: "jules", Text: strings.Repeat("b", 40)}, {HostID: "mara", Text: strings.Repeat("c", 20)}}
	_, value := encodedFixture(t, part)
	decoded, err := opus.Decode(value.Packets, value.InputRate, value.Channels, value.PreSkip, len(part.PCM)/2)
	if err != nil {
		t.Fatal(err)
	}
	want, got := MapVoices(part, turns), MapVoices(decoded, turns)
	if len(want.Levels) != len(got.Levels) || len(want.Turns) != len(got.Turns) {
		t.Fatal("stationary fixture extent changed")
	}
	worst, sum := 0, 0
	for i, level := range got.Levels {
		difference := int(math.Abs(float64(level - want.Levels[i])))
		worst, sum = max(worst, difference), sum+difference
	}
	for i, turn := range got.Turns {
		if turn.HostID != want.Turns[i].HostID || math.Abs(turn.Start-want.Turns[i].Start) > 0.1 || math.Abs(turn.End-want.Turns[i].End) > 0.1 {
			t.Fatalf("stationary turn drift: %+v -> %+v", want.Turns[i], turn)
		}
	}
	t.Logf("stationary harmonic loudness drift: maximum=%d mean=%.3f (not a speech-quality result)", worst, float64(sum)/float64(len(got.Levels)))
}

func TestOpusPreSkipAlignmentWithBroadbandMarker(t *testing.T) {
	// A deterministic broadband signal makes a delay distinguishable from
	// the phase ambiguity of a periodic tone. Exclude codec startup/end effects
	// from correlation; the absolute offset remains on the original PCM clock.
	part := providers.Audio{PCM: make([]byte, 24017*2), SampleRate: 24000, Channels: 1}
	random := rand.New(rand.NewPCG(23, 71))
	for n := 0; n < len(part.PCM)/2; n++ {
		binary.LittleEndian.PutUint16(part.PCM[n*2:], uint16(int16(random.IntN(24001)-12000)))
	}
	_, value := encodedFixture(t, part)
	lag := func(skip int) int {
		decoded, err := opus.Decode(value.Packets, 24000, 1, skip, len(part.PCM)/2)
		if err != nil {
			t.Fatal(err)
		}
		best, bestScore := 0, math.Inf(-1)
		for shift := -80; shift <= 80; shift++ {
			score := 0.0
			for n := 1000; n < 22000; n++ {
				a := float64(int16(binary.LittleEndian.Uint16(part.PCM[n*2:])))
				b := float64(int16(binary.LittleEndian.Uint16(decoded.PCM[(n+shift)*2:])))
				score += a * b
			}
			if score > bestScore {
				best, bestScore = shift, score
			}
		}
		return best
	}
	if got := lag(value.PreSkip); math.Abs(float64(got)) > 2 {
		t.Fatalf("trimmed PCM marker shifted by %d samples", got)
	}
	// Negative control: discarding 2 ms too much must visibly move the marker.
	if got := lag(value.PreSkip + 96); math.Abs(float64(got)) < 40 {
		t.Fatalf("correlation missed intentionally wrong pre-skip: %d", got)
	}
}

func TestLookupLegacyAndOpusAndMixedAssembly(t *testing.T) {
	dir := t.TempDir()
	m := &Manager{Dir: dir}
	part := record(24000, voice(0.3, 220, low))
	opusRaw, _ := encodedFixture(t, part)
	var combined providers.Audio
	for i, format := range []string{"", "opus"} {
		key := domain.Hash("mixed-fixture", fmt.Sprint(i))
		asset := Asset{Key: key, Format: format, SampleRate: 24000, Channels: 1, DurationSeconds: 0.3}
		raw, _ := json.Marshal(asset)
		if err := os.WriteFile(filepath.Join(dir, key+".json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.CachedAsset(key); !errors.Is(err, ErrNotReady) {
			t.Fatal("missing format-selected media was ready")
		}
		media := WAV(part)
		if format == "opus" {
			media = opusRaw
		}
		if err := os.WriteFile(asset.MediaPath(dir), media, 0600); err != nil {
			t.Fatal(err)
		}
		got, err := m.CachedAsset(key)
		if err != nil || got.Format != format || got.Path != asset.MediaPath(dir) {
			t.Fatalf("lookup: %+v %v", got, err)
		}
		if err := appendAsset(&combined, got); err != nil {
			t.Fatal(err)
		}
	}
	if len(combined.PCM) != len(part.PCM)*2 || !bytes.Equal(combined.PCM[:len(part.PCM)], part.PCM) {
		t.Fatal("mixed assembly changed WAV frames or trimmed Opus length")
	}
	key := domain.Hash("unknown-format")
	raw, _ := json.Marshal(Asset{Key: key, Format: "ogg"})
	if err := os.WriteFile(filepath.Join(dir, key+".json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CachedAsset(key); err == nil || errors.Is(err, ErrNotReady) {
		t.Fatal("unknown format treated as a missing purchasable recording")
	}
}

type pcmFixtureSpeech struct{ part providers.Audio }

func (s pcmFixtureSpeech) Info() providers.Info {
	return providers.Info{Name: "synthetic-codec-fixture", Mode: "generated"}
}

func (s pcmFixtureSpeech) Synthesize(context.Context, providers.SpeechRequest) (providers.Audio, error) {
	return s.part, nil
}

func TestWriterPolicyAndUnsupportedRateWAV(t *testing.T) {
	for _, rate := range []int{8000, 16000, 24000, 44100, 48000, 96000} {
		t.Run(fmt.Sprint(rate), func(t *testing.T) {
			part := record(rate, voice(float64(rate+17)/float64(rate), 220, low))
			m := &Manager{Dir: t.TempDir(), Speech: pcmFixtureSpeech{part}}
			key := domain.Hash("writer-policy", fmt.Sprint(rate))
			asset, err := m.publish(context.Background(), key, part)
			if err != nil {
				t.Fatal(err)
			}
			wantOpus := WriteOpusRecordings && (rate == 24000 || rate == 48000)
			if (asset.Format == "opus") != wantOpus {
				t.Fatalf("rate %d wrote %q", rate, asset.Format)
			}
			if asset.DurationSeconds != float64(len(part.PCM))/float64(rate*2) {
				t.Fatal("duration did not retain exact PCM frames")
			}
			decoded, err := readPCM(asset)
			if err != nil || len(decoded.PCM) != len(part.PCM) || decoded.SampleRate != rate {
				t.Fatalf("stored PCM extent: %v %+v", err, asset)
			}
			if !wantOpus && !bytes.Equal(decoded.PCM, part.PCM) {
				t.Fatal("WAV fallback altered samples")
			}
			// Changing writer policy cannot rewrite existing media: normal
			// lookups retain this exact key/format and never invoke speech.
			cached, err := m.CachedAsset(key)
			if err != nil || cached.Format != asset.Format || cached.Path != asset.Path {
				t.Fatal("persisted writer format was not reused", err)
			}
		})
	}
}

func TestMonoSpeechMixPreservesFrames(t *testing.T) {
	part := providers.Audio{PCM: []byte{0xff, 0x7f, 0xff, 0x7f, 0, 0x80, 0, 0x80, 0xff, 0x7f, 0, 0x80}, SampleRate: 24000, Channels: 2}
	mono := monoPCM(part)
	if mono.Channels != 1 || mono.SampleRate != part.SampleRate || len(mono.PCM) != len(part.PCM)/2 || !bytes.Equal(mono.PCM, []byte{0xff, 0x7f, 0, 0x80, 0, 0}) {
		t.Fatalf("mono speech mix overflowed or changed frame count: %+v", mono)
	}
}

func TestEncodeSlotBoundAndWaitingCancellation(t *testing.T) {
	part := record(24000, voice(0.1, 220, low))
	// Occupy the sole actual encode slot, then prove neither an independent
	// recording nor a canceled waiter can bypass the limit.
	encodeSlots <- struct{}{}
	defer func() { <-encodeSlots }()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, err := encodeMP4(ctx, part); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("encoder bypassed its one-slot bound: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled waiter did not leave")
	}
}

// RILL_WRITE_OPUS_FIXTURE is an explicit maintenance action, never a normal
// test side effect. The fixture is a synthetic 2-second tone, not speech.
func TestGenerateOpusBrowserFixture(t *testing.T) {
	path := os.Getenv("RILL_WRITE_OPUS_FIXTURE")
	if path == "" {
		t.Skip("set RILL_WRITE_OPUS_FIXTURE to regenerate the synthetic fixture")
	}
	part := providers.Audio{SampleRate: 24000, Channels: 1, PCM: make([]byte, 24000*2*2)}
	for n := 0; n < len(part.PCM)/2; n++ {
		binary.LittleEndian.PutUint16(part.PCM[n*2:], uint16(int16(7000*math.Sin(2*math.Pi*440*float64(n)/24000))))
	}
	raw, _ := encodedFixture(t, part)
	if err := os.WriteFile(path, raw, 0644); err != nil {
		t.Fatal(err)
	}
	t.Logf("synthetic fixture: %d bytes, exactly2.000seconds", len(raw))
}

func BenchmarkOpusFourMinutes(b *testing.B) {
	// Synthetic two-voice signal with 120 ms pauses. Provider speech and human
	// quality assessment are deliberately not part of this CPU measurement.
	part := record(24000, voice(59.88, 150, low), pause(0.12), voice(59.88, 260, high), pause(0.12), voice(59.88, 150, low), pause(0.12), voice(60, 260, high))
	b.ResetTimer()
	for range b.N {
		var before, after syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &before); err != nil {
			b.Fatal(err)
		}
		raw, err := encodeMP4(context.Background(), part)
		if err != nil {
			b.Fatal(err)
		}
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &after); err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(after.Utime.Nano()-before.Utime.Nano())/1e9, "user-cpu-seconds")
		b.ReportMetric(float64(after.Stime.Nano()-before.Stime.Nano())/1e9, "system-cpu-seconds")
		b.ReportMetric(float64(len(raw)), "mp4-bytes")
	}
	b.ReportMetric(float64(len(part.PCM)+44), "wav-bytes")
}
