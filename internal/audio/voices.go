package audio

import (
	"errors"
	"math"
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

// VoiceFrameMilliseconds is the loudness resolution a visualizer receives.
const VoiceFrameMilliseconds = 50

const frameSeconds = float64(VoiceFrameMilliseconds) / 1000

// VoiceMap describes a recording for visualizers and transcript following:
// how loud each frame is, and when each turn of the script plays.
type VoiceMap struct {
	FrameMilliseconds int        `json:"frame_ms"`
	Levels            []int      `json:"levels"`
	Turns             []TurnSpan `json:"turns"`
}

// TurnSpan is one host's turn, in seconds from the start of the recording.
type TurnSpan struct {
	HostID string  `json:"host_id"`
	Start  float64 `json:"start"`
	End    float64 `json:"end"`
}

// MapVoices measures loudness per frame (0–100, relative to the recording's
// loud speech) and places each turn. Dialogue speech providers return one
// recording without timings, so each handoff starts from the turns' shares of
// the script's text, moves to where the voice changes when the two hosts sound
// different, and settles in the pause between them.
func MapVoices(part providers.Audio, turns []domain.Turn) VoiceMap {
	value := VoiceMap{FrameMilliseconds: VoiceFrameMilliseconds, Levels: []int{}, Turns: []TurnSpan{}}
	frames := measureFrames(part)
	if len(frames.rms) == 0 {
		return value
	}
	reference := loudSpeech(frames.rms)
	value.Levels = make([]int, len(frames.rms))
	for frame, level := range frames.rms {
		if reference > 0 {
			value.Levels[frame] = int(math.Round(math.Min(1, level/reference) * 100))
		}
	}
	value.Turns = placeTurns(frames, reference, turns)
	return value
}

// loudSpeech is the 95th percentile of audible frames, so a single peak does
// not flatten every other frame.
func loudSpeech(rms []float64) float64 {
	audible := []float64{}
	for _, level := range rms {
		if level > 0.003 {
			audible = append(audible, level)
		}
	}
	if len(audible) == 0 {
		return 0
	}
	sort.Float64s(audible)
	return audible[min(len(audible)-1, len(audible)*95/100)]
}

func placeTurns(frames frameMeasures, reference float64, turns []domain.Turn) []TurnSpan {
	spans := []TurnSpan{}
	if len(turns) == 0 || frames.duration <= 0 {
		return spans
	}
	estimates := textShares(turns, frames.duration)
	speaker := hostVoices(frames, reference, turns, estimates)
	boundaries := []float64{0}
	for i := 1; i < len(turns); i++ {
		earliest, at := boundaries[i-1]+0.3, estimates[i]
		if speaker != nil && turns[i-1].HostID != turns[i].HostID {
			// Search no further than the middle of either neighbouring turn, so a
			// short reply cannot pull the handoff past the following turn.
			from := max(earliest, (estimates[i-1]+estimates[i])/2, at-3)
			to := min((estimates[i]+estimates[i+1])/2, at+3)
			at = voiceChange(speaker, turns[i-1].HostID, turns[i].HostID, from, to, at)
		}
		boundaries = append(boundaries, quietestNear(frames.rms, at, earliest))
	}
	boundaries = append(boundaries, frames.duration)
	for i, turn := range turns {
		spans = append(spans, TurnSpan{HostID: turn.HostID, Start: round3(boundaries[i]), End: round3(math.Max(boundaries[i], boundaries[i+1]))})
	}
	return spans
}

// textShares estimates each turn's boundaries from its share of the script's
// text, plus a fixed allowance for the pause between speakers.
func textShares(turns []domain.Turn, duration float64) []float64 {
	weights, total := make([]float64, len(turns)), 0.0
	for i, turn := range turns {
		weights[i] = float64(utf8.RuneCountInString(turn.Text)) + 8
		total += weights[i]
	}
	boundaries, elapsed := []float64{0}, 0.0
	for _, weight := range weights[:len(weights)-1] {
		elapsed += weight / total * duration
		boundaries = append(boundaries, elapsed)
	}
	return append(boundaries, duration)
}

// hostVoices labels each audible frame with the host whose voice it sounds
// like. It learns each voice from the middle of that host's turns, where the
// text estimate is least likely to reach a neighbour, and returns nil unless
// the script has exactly two hosts whose voices it can tell apart.
func hostVoices(frames frameMeasures, reference float64, turns []domain.Turn, estimates []float64) []string {
	hosts := []string{}
	for _, turn := range turns {
		if !slices.Contains(hosts, turn.HostID) {
			hosts = append(hosts, turn.HostID)
		}
	}
	if len(hosts) != 2 || reference <= 0 {
		return nil
	}
	audible := func(frame int) bool { return frames.rms[frame] >= 0.15*reference }
	samples := [2][][]float64{}
	for i, turn := range turns {
		class := slices.Index(hosts, turn.HostID)
		start, length := estimates[i], estimates[i+1]-estimates[i]
		last := min(len(frames.rms), int((start+0.7*length)/frameSeconds))
		for frame := int((start + 0.3*length) / frameSeconds); frame < last; frame++ {
			if audible(frame) {
				samples[class] = append(samples[class], frames.timbre[frame])
			}
		}
	}
	classify, ok := discriminant(samples)
	if !ok {
		return nil
	}
	speaker := make([]string, len(frames.rms))
	for frame := range speaker {
		if audible(frame) {
			speaker[frame] = hosts[classify(frames.timbre[frame])]
		}
	}
	return speaker
}

// voiceChange finds where, between from and to, the outgoing host's voice
// gives way to the incoming one: the split the most audible frames agree
// with. Ties go to the split nearest the text estimate.
func voiceChange(speaker []string, outgoing, incoming string, from, to, estimate float64) float64 {
	first, last := max(0, int(from/frameSeconds)), min(len(speaker), int(to/frameSeconds))
	if first >= last {
		return estimate
	}
	// A split before the first frame leaves every frame on the incoming side;
	// moving it past a frame moves that frame to the outgoing side.
	agree := 0
	for _, host := range speaker[first:last] {
		if host == incoming {
			agree++
		}
	}
	best, bestAgree := first, agree
	for frame := first; frame < last; frame++ {
		switch speaker[frame] {
		case outgoing:
			agree++
		case incoming:
			agree--
		}
		split := frame + 1
		if agree > bestAgree || agree == bestAgree && math.Abs(float64(split)*frameSeconds-estimate) < math.Abs(float64(best)*frameSeconds-estimate) {
			best, bestAgree = split, agree
		}
	}
	return float64(best) * frameSeconds
}

// quietestNear finds the quietest quarter second within a second of a
// boundary, never before the earliest allowed moment, and settles in the
// middle of that quiet stretch so a handoff lands inside the pause.
func quietestNear(rms []float64, estimate, earliest float64) float64 {
	quiet := func(frame int) float64 { return rms[frame-2] + rms[frame-1] + rms[frame] + rms[frame+1] + rms[frame+2] }
	at := func(frame float64) float64 { return (frame + 0.5) * frameSeconds }
	from := max(int(math.Max(earliest, estimate-1)/frameSeconds), 2)
	to := min(int((estimate+1)/frameSeconds), len(rms)-3)
	best, bestLevel := -1, math.Inf(1)
	for frame := from; frame <= to; frame++ {
		level := quiet(frame)
		if level < bestLevel-1e-9 || level <= bestLevel+1e-9 && math.Abs(at(float64(frame))-estimate) < math.Abs(at(float64(best))-estimate) {
			best, bestLevel = frame, level
		}
	}
	if best < 0 {
		return math.Max(estimate, earliest)
	}
	first, last := best, best
	for first > from && quiet(first-1) <= bestLevel*1.25+1e-6 {
		first--
	}
	for last < to && quiet(last+1) <= bestLevel*1.25+1e-6 {
		last++
	}
	return math.Max(at(float64(first+last)/2), earliest)
}

func round3(value float64) float64 { return math.Round(value*1000) / 1000 }

// voiceMapsKept bounds the voice maps held in memory; each is a few kilobytes.
const voiceMapsKept = 128

// voiceAnalysisSlots bounds how many recordings the process measures at once:
// a first read decodes and analyzes a whole recording, and anonymous visitors can
// ask for many recordings at the same time.
var voiceAnalysisSlots = make(chan struct{}, 2)

// measureVoiceMap reads and analyzes one recording.
var measureVoiceMap = func(asset Asset, turns []domain.Turn) (VoiceMap, error) {
	part, err := readPCM(asset)
	if err != nil {
		return VoiceMap{}, err
	}
	value := MapVoices(part, turns)
	if len(asset.DialogueChunks) == 0 {
		return value, nil
	}
	// Each synthesis request has measured duration. Estimate speaker handoffs
	// only within that request, then translate them by its exact PCM offset.
	// Metadata is stored with the asset so cached reads after restart retain
	// these anchors without purchasing or inferring another recording.
	spans := []TurnSpan{}
	sampleEnd, turnEnd := 0, 0
	for _, chunk := range asset.DialogueChunks {
		if chunk.StartSample != sampleEnd || chunk.EndSample <= chunk.StartSample || chunk.EndSample > len(part.PCM)/(2*part.Channels) || chunk.TurnStart != turnEnd || chunk.TurnEnd <= chunk.TurnStart || chunk.TurnEnd > len(turns) {
			return VoiceMap{}, errors.New("recording has invalid dialogue chunk timings")
		}
		audio := providers.Audio{PCM: part.PCM[chunk.StartSample*2*part.Channels : chunk.EndSample*2*part.Channels], SampleRate: part.SampleRate, Channels: part.Channels}
		frames := measureFrames(audio)
		offset := float64(chunk.StartSample) / float64(part.SampleRate)
		for _, span := range placeTurns(frames, loudSpeech(frames.rms), turns[chunk.TurnStart:chunk.TurnEnd]) {
			span.Start, span.End = round3(span.Start+offset), round3(span.End+offset)
			spans = append(spans, span)
		}
		sampleEnd, turnEnd = chunk.EndSample, chunk.TurnEnd
	}
	if sampleEnd != len(part.PCM)/(2*part.Channels) || turnEnd != len(turns) {
		return VoiceMap{}, errors.New("recording has incomplete dialogue chunk timings")
	}
	value.Turns = spans
	return value, nil
}

// voiceAnalysis is one recording's measurement in progress, shared by every
// read that arrives before it finishes.
type voiceAnalysis struct {
	done  chan struct{}
	value VoiceMap
	err   error
}

var errVoiceMapInterrupted = errors.New("the recording's voice map could not be measured")

// VoiceMap returns the asset's voice map, measuring its PCM on first use. The
// asset key pins both the audio and its script, so a kept map stays valid.
// Maps live in memory rather than beside the recording: recovery snapshots
// accept only the database, recordings and their metadata.
func (m *Manager) VoiceMap(asset Asset, turns []domain.Turn) (VoiceMap, error) {
	m.voiceMu.Lock()
	if value, ok := m.voiceMaps[asset.Key]; ok {
		m.voiceMu.Unlock()
		return value, nil
	}
	if pending, ok := m.voicePending[asset.Key]; ok {
		m.voiceMu.Unlock()
		<-pending.done
		return pending.value, pending.err
	}
	pending := &voiceAnalysis{done: make(chan struct{}), err: errVoiceMapInterrupted}
	if m.voicePending == nil {
		m.voicePending = map[string]*voiceAnalysis{}
	}
	m.voicePending[asset.Key] = pending
	m.voiceMu.Unlock()
	// Waiting reads are released even if the measurement panics; only a
	// finished measurement is kept.
	defer func() {
		m.voiceMu.Lock()
		delete(m.voicePending, asset.Key)
		if pending.err == nil {
			m.keepVoiceMap(asset.Key, pending.value)
		}
		m.voiceMu.Unlock()
		close(pending.done)
	}()
	voiceAnalysisSlots <- struct{}{}
	defer func() { <-voiceAnalysisSlots }()
	pending.value, pending.err = measureVoiceMap(asset, turns)
	return pending.value, pending.err
}

// keepVoiceMap holds a measured map, forgetting the oldest beyond the bound.
// The caller holds voiceMu.
func (m *Manager) keepVoiceMap(key string, value VoiceMap) {
	if m.voiceMaps == nil {
		m.voiceMaps = map[string]VoiceMap{}
	}
	if _, ok := m.voiceMaps[key]; !ok {
		m.voiceKeys = append(m.voiceKeys, key)
		if len(m.voiceKeys) > voiceMapsKept {
			delete(m.voiceMaps, m.voiceKeys[0])
			m.voiceKeys = m.voiceKeys[1:]
		}
	}
	m.voiceMaps[key] = value
}
