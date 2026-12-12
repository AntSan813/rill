package audio

import (
	"encoding/binary"
	"errors"
	"math"
	"math/cmplx"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

// clip is one stretch of a synthetic mono recording: a voice made of a
// fundamental and harmonic weights, or silence when it has no harmonics.
type clip struct {
	seconds     float64
	fundamental float64
	harmonics   []float64
}

var (
	low  = []float64{1, 0.5, 0.3}
	high = []float64{1, 0.1, 0.6}
)

func voice(seconds, fundamental float64, harmonics []float64) clip {
	return clip{seconds, fundamental, harmonics}
}
func pause(seconds float64) clip { return clip{seconds: seconds} }

func record(rate int, clips ...clip) providers.Audio {
	noise := rand.New(rand.NewPCG(1, 2))
	pcm := []byte{}
	for _, c := range clips {
		for n := range int(math.Round(c.seconds * float64(rate))) {
			v := 0.0
			for h, weight := range c.harmonics {
				v += weight * math.Sin(2*math.Pi*c.fundamental*float64(h+1)*float64(n)/float64(rate))
			}
			if len(c.harmonics) > 0 {
				v = 0.3*v + 0.01*noise.NormFloat64()
			}
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v*32767)))
		}
	}
	return providers.Audio{PCM: pcm, SampleRate: rate, Channels: 1}
}

func TestMapVoicesSnapsTurnsToTheHandoffPauses(t *testing.T) {
	// One voice for both hosts, so only the 120 ms pauses can place the turns.
	part := record(24000, voice(1.0, 220, low), pause(0.12), voice(2.0, 220, low), pause(0.12), voice(1.5, 220, low))
	// Text shares deliberately disagree with the spoken lengths (10%, 55%, 35%
	// against 22%, 44%, 33%).
	turns := []domain.Turn{{HostID: "mara", Text: strings.Repeat("a", 20)}, {HostID: "jules", Text: strings.Repeat("b", 120)}, {HostID: "mara", Text: strings.Repeat("c", 75)}}
	value := MapVoices(part, turns)
	if value.FrameMilliseconds != 50 || len(value.Turns) != 3 {
		t.Fatalf("unexpected map shape: %+v", value.Turns)
	}
	for i, want := range []float64{1.06, 3.18} {
		if got := value.Turns[i].End; math.Abs(got-want) > 0.04 {
			t.Fatalf("boundary %d at %.3fs, want the middle of the pause near %.2fs", i, got, want)
		}
		if value.Turns[i+1].Start != value.Turns[i].End {
			t.Fatalf("turns %d and %d do not meet: %+v", i, i+1, value.Turns)
		}
	}
	if value.Turns[0].HostID != "mara" || value.Turns[1].HostID != "jules" || value.Turns[0].Start != 0 || math.Abs(value.Turns[2].End-4.74) > 0.01 {
		t.Fatalf("turn hosts or extent wrong: %+v", value.Turns)
	}
	// Speech frames read as loud and the pauses as silent.
	if value.Levels[10] < 90 || value.Levels[21] > 5 {
		t.Fatalf("levels do not separate speech from the pause: speech %d, pause %d", value.Levels[10], value.Levels[21])
	}
}

func TestMapVoicesFollowsTheVoiceChangeAcrossAMisleadingPause(t *testing.T) {
	// Mara pauses for half a second mid-turn, right where the text share puts
	// the handoff; Jules starts after a short pause three seconds later.
	turns := []domain.Turn{{HostID: "mara", Text: strings.Repeat("a", 30)}, {HostID: "jules", Text: strings.Repeat("b", 70)}}
	conversation := func(jules clip) providers.Audio {
		return record(24000, voice(3.0, 150, low), pause(0.5), voice(2.5, 150, low), pause(0.15), jules)
	}
	if got := MapVoices(conversation(voice(4.0, 260, high)), turns).Turns[0].End; math.Abs(got-6.075) > 0.06 {
		t.Fatalf("handoff at %.3fs, want the pause where the voice changes at 6.075s", got)
	}
	// With identical voices nothing tells the turns apart, so the handoff stays
	// in the pause nearest the text estimate.
	if got := MapVoices(conversation(voice(4.0, 150, low)), turns).Turns[0].End; math.Abs(got-3.25) > 0.06 {
		t.Fatalf("handoff at %.3fs, want the mid-turn pause at 3.25s when the voices match", got)
	}
}

func TestMapVoicesHandlesEmptyInput(t *testing.T) {
	if value := MapVoices(providers.Audio{}, nil); len(value.Levels) != 0 || len(value.Turns) != 0 {
		t.Fatalf("empty audio produced a map: %+v", value)
	}
	silent := providers.Audio{PCM: make([]byte, 24000*2), SampleRate: 24000, Channels: 1}
	value := MapVoices(silent, []domain.Turn{{HostID: "mara", Text: "Only one turn."}})
	if len(value.Turns) != 1 || value.Turns[0].Start != 0 || value.Turns[0].End != 1 {
		t.Fatalf("a single turn should span the recording: %+v", value.Turns)
	}
	for _, level := range value.Levels {
		if level != 0 {
			t.Fatal("silence was given loudness")
		}
	}
}

func TestVoiceMapIsKeptInMemoryNotBesideTheRecording(t *testing.T) {
	for _, format := range []string{"", "opus"} {
		t.Run("format-"+format, func(t *testing.T) {
			dir, key := t.TempDir(), "0123456789abcdef01234567"
			asset := Asset{Key: key, Format: format}
			asset.Path = asset.MediaPath(dir)
			part := record(24000, voice(1, 150, low), pause(0.2), voice(1, 260, high))
			raw := WAV(part)
			if format == "opus" {
				raw, _ = encodedFixture(t, part)
			}
			if err := os.WriteFile(asset.Path, raw, 0o644); err != nil {
				t.Fatal(err)
			}
			turns := []domain.Turn{{HostID: "mara", Text: "One."}, {HostID: "jules", Text: "Two."}}
			m := &Manager{Dir: dir}
			first, err := m.VoiceMap(asset, turns)
			if err != nil || len(first.Turns) != 2 {
				t.Fatalf("voice map was not measured: %v %+v", err, first.Turns)
			}
			// Recovery snapshots refuse unknown files in the recordings directory.
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Fatalf("the voice map wrote beside the recording: %d entries", len(entries))
			}
			if err := os.Remove(asset.Path); err != nil {
				t.Fatal(err)
			}
			if second, err := m.VoiceMap(asset, turns); err != nil || !reflect.DeepEqual(first, second) {
				t.Fatalf("a kept voice map was measured again: %v", err)
			}
		})
	}
}

func TestConcurrentFirstReadsShareOneBoundedMeasurement(t *testing.T) {
	release, started := make(chan struct{}), make(chan string, 64)
	var running, most, measured atomic.Int32
	original := measureVoiceMap
	measureVoiceMap = func(asset Asset, turns []domain.Turn) (VoiceMap, error) {
		measured.Add(1)
		now := running.Add(1)
		for {
			if seen := most.Load(); now <= seen || most.CompareAndSwap(seen, now) {
				break
			}
		}
		started <- asset.Key
		<-release
		running.Add(-1)
		return VoiceMap{FrameMilliseconds: VoiceFrameMilliseconds, Levels: []int{len(asset.Key)}, Turns: []TurnSpan{}}, nil
	}
	t.Cleanup(func() { measureVoiceMap = original })
	m := &Manager{}
	keys := []string{"same", "same", "same", "same", "same", "other-1", "other-2", "other-3"}
	var group sync.WaitGroup
	results := make([]VoiceMap, len(keys))
	for index, key := range keys {
		group.Add(1)
		go func() {
			defer group.Done()
			value, err := m.VoiceMap(Asset{Key: key}, nil)
			if err != nil {
				t.Error(err)
			}
			results[index] = value
		}()
	}
	// Two measurements start; the rest wait for a slot or for the same key's result.
	<-started
	<-started
	select {
	case key := <-started:
		t.Fatalf("a third measurement (%s) ran while two were in progress", key)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	group.Wait()
	if measured.Load() != 4 || most.Load() > 2 {
		t.Fatalf("measurements = %d, most at once = %d; want one per recording, at most two at once", measured.Load(), most.Load())
	}
	for index, key := range keys {
		if len(results[index].Levels) != 1 || results[index].Levels[0] != len(key) {
			t.Fatalf("read %d of %s received another recording's map: %+v", index, key, results[index])
		}
	}
	if _, err := m.VoiceMap(Asset{Key: "same"}, nil); err != nil || measured.Load() != 4 {
		t.Fatal("a finished measurement was not kept")
	}
}

func TestAnInterruptedMeasurementReleasesWaitingReadsAndIsNotKept(t *testing.T) {
	original := measureVoiceMap
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	measureVoiceMap = func(Asset, []domain.Turn) (VoiceMap, error) {
		once.Do(func() { close(entered) })
		<-release
		panic("decoder failure")
	}
	t.Cleanup(func() { measureVoiceMap = original })
	m := &Manager{}
	waiting := make(chan error, 1)
	go func() {
		defer func() { _ = recover() }()
		_, _ = m.VoiceMap(Asset{Key: "broken"}, nil)
	}()
	<-entered
	go func() {
		// Arriving after the measurement ended would start a second one.
		defer func() {
			if recover() != nil {
				waiting <- errors.New("the waiting read measured the recording itself")
			}
		}()
		_, err := m.VoiceMap(Asset{Key: "broken"}, nil)
		waiting <- err
	}()
	time.Sleep(100 * time.Millisecond)
	close(release)
	select {
	case err := <-waiting:
		if !errors.Is(err, errVoiceMapInterrupted) {
			t.Fatalf("waiting read got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a panicking measurement left its waiting read blocked")
	}
	measureVoiceMap = func(Asset, []domain.Turn) (VoiceMap, error) { return VoiceMap{Levels: []int{1}}, nil }
	if value, err := m.VoiceMap(Asset{Key: "broken"}, nil); err != nil || len(value.Levels) != 1 {
		t.Fatal("an interrupted measurement was kept or blocked the next read", value, err)
	}
	if len(voiceAnalysisSlots) != 0 {
		t.Fatal("an interrupted measurement kept its slot")
	}
}

func TestFFTMatchesTheDiscreteFourierTransform(t *testing.T) {
	const n = 16
	values := rand.New(rand.NewPCG(3, 4))
	re, im, cos, sin := make([]float64, n), make([]float64, n), make([]float64, n/2), make([]float64, n/2)
	input := make([]complex128, n)
	for i := range input {
		re[i], im[i] = values.Float64()-0.5, values.Float64()-0.5
		input[i] = complex(re[i], im[i])
	}
	for k := range cos {
		cos[k], sin[k] = math.Cos(-2*math.Pi*float64(k)/n), math.Sin(-2*math.Pi*float64(k)/n)
	}
	fft(re, im, cos, sin)
	for k := range n {
		want := complex(0, 0)
		for i, v := range input {
			want += v * cmplx.Exp(complex(0, -2*math.Pi*float64(k*i)/n))
		}
		if cmplx.Abs(complex(re[k], im[k])-want) > 1e-9 {
			t.Fatalf("bin %d is %v, want %v", k, complex(re[k], im[k]), want)
		}
	}
}
