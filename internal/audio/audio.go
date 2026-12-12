// Package audio assembles provider-neutral PCM into cached WAV or Opus/MP4 assets.
package audio

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/AntSan813/rill/internal/audio/opus"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

var ErrNotReady = errors.New("audio has not been rendered")

var validAssetKey = regexp.MustCompile(`^[a-f0-9]{24}$`)

// WriteOpusRecordings is the single two-release writer switch. Ship Release A
// with false (dual-format readers, WAV writer), retain it as the rollback target,
// then build Release B with true. Existing recordings are never transcoded.
const WriteOpusRecordings = true

func (m *Manager) CachedAsset(key string) (Asset, error) {
	if !validAssetKey.MatchString(key) {
		return Asset{}, ErrNotReady
	}
	return m.lookup(key)
}

type Asset struct {
	Key             string          `json:"key"`
	Format          string          `json:"format,omitempty"` // empty is legacy WAV; opus is MP4
	Path            string          `json:"-"`
	DurationSeconds float64         `json:"duration_seconds"`
	SampleRate      int             `json:"sample_rate"`
	Channels        int             `json:"channels"`
	CreatedAt       time.Time       `json:"created_at"`
	Provider        providers.Info  `json:"provider"`
	DialogueChunks  []DialogueChunk `json:"dialogue_chunks,omitempty"`
}

// DialogueChunk retains measured PCM sample offsets and its half-open turn
// range. Existing recordings without these timings use whole-script estimates.
type DialogueChunk struct {
	StartSample int `json:"start_sample"`
	EndSample   int `json:"end_sample"`
	TurnStart   int `json:"turn_start"`
	TurnEnd     int `json:"turn_end"`
}

func (asset Asset) MediaPath(dir string) string {
	switch asset.Format {
	case "":
		return filepath.Join(dir, asset.Key+".wav")
	case "opus":
		return filepath.Join(dir, asset.Key+".mp4")
	default:
		return ""
	}
}

func (asset Asset) ContentType() string {
	if asset.Format == "opus" {
		return "audio/mp4"
	}
	return "audio/wav"
}

func (asset Asset) ETag() string {
	if asset.Format == "opus" {
		return `"` + asset.Key + `.opus"`
	}
	return `"` + asset.Key + `"`
}

type Manager struct {
	Dir       string
	Speech    providers.SpeechProvider
	Models    *providers.Runtime
	Context   context.Context // Final abort lifetime; remains live during graceful HTTP drain.
	Admission *usage.Gate
	Claims    *store.Store // Shared with every process using Dir.
	ProcessID string       // A random per-process identity; generated lazily if omitted.
	mu        sync.Mutex
	jobsMu    sync.Mutex
	jobs      map[string]*recordingJob
	ownerOnce sync.Once
	ownerID   string
	voiceMu   sync.Mutex
	voiceMaps map[string]VoiceMap
	voiceKeys []string
	// voicePending holds measurements in progress, by asset key.
	voicePending map[string]*voiceAnalysis
}
type SegmentReader interface {
	Segment(context.Context, string) (domain.Segment, error)
}

func (m *Manager) segmentKey(segment domain.Segment, hosts []domain.Host) string {
	return segmentAudioKey(segment, hosts, m.SpeechProvider(context.Background()).Info())
}
func (m *Manager) showKey(show domain.Show, hosts []domain.Host) string {
	return showAudioKey(show, hosts, m.SpeechProvider(context.Background()).Info())
}
func (m *Manager) lookup(key string) (Asset, error) {
	raw, err := os.ReadFile(filepath.Join(m.Dir, key+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return Asset{}, ErrNotReady
	}
	if err != nil {
		return Asset{}, err
	}
	var asset Asset
	if err = json.Unmarshal(raw, &asset); err != nil {
		return asset, err
	}
	if asset.Key != key {
		return Asset{}, fmt.Errorf("recording metadata key does not match its filename")
	}
	asset.Path = asset.MediaPath(m.Dir)
	if asset.Path == "" {
		return Asset{}, fmt.Errorf("unsupported recording format %q", asset.Format)
	}
	if _, err = os.Stat(asset.Path); errors.Is(err, os.ErrNotExist) {
		return Asset{}, ErrNotReady
	}
	return asset, err
}
func (m *Manager) SegmentAsset(segment domain.Segment, hosts []domain.Host) (Asset, error) {
	return m.SegmentAssetContext(context.Background(), segment, hosts, "")
}
func (m *Manager) ShowAsset(show domain.Show, hosts []domain.Host) (Asset, error) {
	return m.ShowAssetContext(context.Background(), show, hosts, "")
}

func (m *Manager) RenderSegment(ctx context.Context, segment domain.Segment, hosts []domain.Host) (Asset, error) {
	ctx = m.PinModels(ctx)
	if cached, err := m.SegmentAssetContext(ctx, segment, hosts, ""); err == nil {
		return cached, nil
	} else if !errors.Is(err, ErrNotReady) {
		return Asset{}, err
	}
	speech := m.SpeechProvider(ctx)
	if speech == nil {
		return Asset{}, providers.ErrUnavailable
	}
	key := segmentAudioKey(segment, hosts, speech.Info())
	return m.sharedRecording(ctx, key, func(jobCtx context.Context) (Asset, error) {
		return m.render(jobCtx, key, segment.Turns, hosts)
	})
}

// RenderShow preserves standalone segments and synthesizes transitions separately.
func (m *Manager) RenderShow(ctx context.Context, show domain.Show, reader SegmentReader, hosts []domain.Host) (Asset, error) {
	ctx = m.PinModels(ctx)
	if cached, err := m.ShowAssetContext(ctx, show, hosts, ""); err == nil {
		return cached, nil
	} else if !errors.Is(err, ErrNotReady) {
		return Asset{}, err
	}
	speech := m.SpeechProvider(ctx)
	if speech == nil {
		return Asset{}, providers.ErrUnavailable
	}
	return m.sharedRecording(ctx, showAudioKey(show, hosts, speech.Info()), func(jobCtx context.Context) (Asset, error) {
		return m.renderShow(jobCtx, show, reader, hosts)
	})
}

func (m *Manager) renderShow(ctx context.Context, show domain.Show, reader SegmentReader, hosts []domain.Host) (Asset, error) {
	key := showAudioKey(show, hosts, m.SpeechProvider(ctx).Info())
	if asset, err := m.lookup(key); err == nil {
		return asset, nil
	} else if !errors.Is(err, ErrNotReady) {
		return Asset{}, err
	}
	combined := providers.Audio{}
	for _, item := range show.Items {
		segment, err := reader.Segment(ctx, item.SegmentID)
		if err != nil {
			return Asset{}, err
		}
		cast := hosts
		if len(segment.Hosts) > 0 {
			cast = segment.Hosts
		}
		asset, err := m.SegmentAssetContext(ctx, segment, cast, "")
		if errors.Is(err, ErrNotReady) {
			asset, err = m.RenderSegment(ctx, segment, cast)
		}
		if err != nil {
			return Asset{}, err
		}
		if err = appendAsset(&combined, asset); err != nil {
			return Asset{}, err
		}
		if len(item.BridgeAfter) > 0 {
			bridge := domain.Segment{ID: domain.Hash("bridge", show.ID, fmt.Sprint(item.Position)), Turns: item.BridgeAfter}
			asset, err = m.SegmentAssetContext(ctx, bridge, hosts, "")
			if errors.Is(err, ErrNotReady) {
				asset, err = m.RenderSegment(ctx, bridge, hosts)
			}
			if err != nil {
				return Asset{}, err
			}
			if err = appendAsset(&combined, asset); err != nil {
				return Asset{}, err
			}
		}
	}
	return m.publish(ctx, key, combined)
}

func appendAsset(combined *providers.Audio, asset Asset) error {
	part, err := readPCM(asset)
	if err != nil {
		return err
	}
	return appendPCM(combined, part)
}

func appendPCM(combined *providers.Audio, part providers.Audio) error {
	if err := validPCM(part); err != nil {
		return err
	}
	if combined.SampleRate == 0 {
		combined.SampleRate = part.SampleRate
		combined.Channels = part.Channels
	}
	if combined.SampleRate != part.SampleRate || combined.Channels != part.Channels {
		return fmt.Errorf("speech provider returned inconsistent audio formats")
	}
	if len(combined.PCM)+len(part.PCM) > 128<<20 {
		return fmt.Errorf("show audio exceeds the local size limit")
	}
	combined.PCM = append(combined.PCM, part.PCM...)
	return nil
}

func (m *Manager) render(ctx context.Context, key string, turns []domain.Turn, hosts []domain.Host) (Asset, error) {
	speech := m.SpeechProvider(ctx)
	if err := ctx.Err(); err != nil {
		return Asset{}, err
	}
	if asset, err := m.lookup(key); err == nil {
		return asset, nil
	} else if !errors.Is(err, ErrNotReady) {
		return Asset{}, err
	}
	if speech == nil || speech.Info().Mode == "unavailable" {
		return Asset{}, providers.ErrUnavailable
	}
	if err := providers.ValidateVoices(speech, hosts); err != nil {
		return Asset{}, err
	}
	if len(turns) == 0 {
		return Asset{}, fmt.Errorf("there is no dialogue to render")
	}
	// Published turns also supply transcripts/captions. Normalize only a private
	// copy, after planning chunks from the original script so frozen admission
	// counts and turn timings keep their existing contract.
	turns = append([]domain.Turn(nil), turns...)
	var chunks [][]domain.Turn
	if dialogueRenderingPolicy(ctx) == DialogueChunksV1 && spokenWords(turns) > limits.SpeechChunkWords {
		chunks = dialogueSpeechChunks(turns)
	}
	for i := range turns {
		turns[i].Text = spokenText(turns[i].Text)
	}
	if provider, ok := speech.(providers.DialogueSpeechProvider); ok {
		if len(chunks) > 0 {
			return m.renderDialogueChunks(ctx, key, provider, chunks, hosts)
		}
		// Exact recording jobs already coalesce this script and cast. Unrelated
		// conversations can use admitted capacity without sharing a speech lock.
		part, err := m.renderDialogue(ctx, provider, turns, hosts)
		if err != nil {
			return Asset{}, err
		}
		return m.publish(ctx, key, part)
	}
	// Separate scripts can share utterances in the legacy turn cache. Keep its
	// generation serialized so the same turn is never purchased twice.
	m.mu.Lock()
	defer m.mu.Unlock()
	if asset, err := m.lookup(key); err == nil {
		return asset, nil
	} else if !errors.Is(err, ErrNotReady) {
		return Asset{}, err
	}
	cast := map[string]domain.Host{}
	for _, host := range hosts {
		cast[host.ID] = host
	}
	combined := providers.Audio{}
	for i, turn := range turns {
		if err := ctx.Err(); err != nil {
			return Asset{}, err
		}
		host, ok := cast[turn.HostID]
		if !ok {
			return Asset{}, fmt.Errorf("audio refers to an unknown host")
		}
		instructions := providers.SpeechStyle(host)
		turnKey := domain.Hash("speech-turn-v2", SpokenTextVersion, turn.Text, host.Voice, instructions, speech.Info().Fingerprint())
		part, err := m.renderTurn(ctx, turnKey, providers.SpeechRequest{Text: turn.Text, Voice: host.Voice, Instructions: instructions})
		if err != nil {
			return Asset{}, err
		}
		if err = validPCM(part); err != nil {
			return Asset{}, err
		}
		if i == 0 {
			combined.SampleRate = part.SampleRate
			combined.Channels = part.Channels
		} else if combined.SampleRate != part.SampleRate || combined.Channels != part.Channels {
			return Asset{}, fmt.Errorf("speech provider returned inconsistent audio formats")
		}
		combined.PCM = append(combined.PCM, part.PCM...)
		if i+1 < len(turns) {
			combined.PCM = append(combined.PCM, make([]byte, part.SampleRate*part.Channels*2*120/1000)...)
		}
		if len(combined.PCM) > 128<<20 {
			return Asset{}, fmt.Errorf("show audio exceeds the local size limit")
		}
	}
	return m.publish(ctx, key, combined)
}

func spokenWords(turns []domain.Turn) int {
	words := 0
	for _, turn := range turns {
		words += len(strings.Fields(turn.Text))
	}
	return words
}

// Dialogue chunks retain whole turns, including a single turn over the limit.
func dialogueSpeechChunks(turns []domain.Turn) [][]domain.Turn {
	var chunks [][]domain.Turn
	start, words := 0, 0
	for i, turn := range turns {
		turnWords := len(strings.Fields(turn.Text))
		if i > start && words+turnWords > limits.SpeechChunkWords {
			chunks = append(chunks, turns[start:i])
			start, words = i, 0
		}
		words += turnWords
	}
	if start < len(turns) {
		chunks = append(chunks, turns[start:])
	}
	return chunks
}

// DialogueSpeechRequests sizes durable transport admission from the same
// whole-turn groups rendering uses. Existing short scripts still need one.
func DialogueSpeechRequests(turns []domain.Turn, policy DialogueRenderingPolicy) int {
	if policy == DialogueSingleRequest {
		return 1
	}
	return max(1, len(dialogueSpeechChunks(turns)))
}

// Full dialogue and chunks share the final speech-input cache. Its versioned
// identity is separate from the immutable publication key, which must remain
// readable by the overlapping/rollback binary and retain existing recordings.
func (m *Manager) renderDialogue(ctx context.Context, provider providers.DialogueSpeechProvider, turns []domain.Turn, hosts []domain.Host) (providers.Audio, error) {
	key := domain.Hash("speech-chunk-v1", SpokenTextVersion, domain.JSONHash(turns), domain.JSONHash(hosts), m.SpeechProvider(ctx).Info().Fingerprint())
	return m.renderCachedSpeech(ctx, key, "speech-chunk:"+key, func(work context.Context) (providers.Audio, error) {
		return provider.SynthesizeDialogue(work, providers.DialogueSpeechRequest{Turns: turns, Hosts: hosts})
	})
}

func (m *Manager) renderDialogueChunks(ctx context.Context, key string, provider providers.DialogueSpeechProvider, chunks [][]domain.Turn, hosts []domain.Host) (Asset, error) {
	combined := providers.Audio{}
	timings := []DialogueChunk{}
	turnStart, sampleStart := 0, 0
	for _, chunk := range chunks {
		if err := ctx.Err(); err != nil {
			return Asset{}, err
		}
		part, err := m.renderDialogue(ctx, provider, chunk, hosts)
		if err != nil {
			return Asset{}, err
		}
		if err := appendPCM(&combined, part); err != nil {
			return Asset{}, err
		}
		turnEnd, sampleEnd := turnStart+len(chunk), sampleStart+len(part.PCM)/(2*part.Channels)
		timings = append(timings, DialogueChunk{StartSample: sampleStart, EndSample: sampleEnd, TurnStart: turnStart, TurnEnd: turnEnd})
		turnStart, sampleStart = turnEnd, sampleEnd
	}
	return m.publish(ctx, key, combined, timings...)
}

func (m *Manager) publish(ctx context.Context, key string, combined providers.Audio, chunks ...DialogueChunk) (Asset, error) {
	if err := validPCM(combined); err != nil {
		return Asset{}, err
	}
	if len(combined.PCM) > 128<<20 {
		return Asset{}, fmt.Errorf("show audio exceeds the local size limit")
	}
	if err := ctx.Err(); err != nil {
		return Asset{}, err
	}
	if err := m.checkClaimFences(ctx); err != nil {
		return Asset{}, err
	}
	asset := Asset{Key: key, DurationSeconds: float64(len(combined.PCM)) / float64(combined.SampleRate*combined.Channels*2), SampleRate: combined.SampleRate, Channels: combined.Channels, CreatedAt: time.Now().UTC(), Provider: m.SpeechProvider(ctx).Info(), DialogueChunks: chunks}
	var raw []byte
	if WriteOpusRecordings && (combined.SampleRate == 24000 || combined.SampleRate == 48000) {
		// The stored speech profile is mono, including future stereo providers.
		combined = monoPCM(combined)
		started := time.Now()
		var err error
		raw, err = encodeMP4(ctx, combined)
		if err != nil {
			return Asset{}, err
		}
		asset.Format, asset.Channels = "opus", combined.Channels
		slog.Info("recording encoded", "audio_key", key, "format", "opus", "audio_seconds", asset.DurationSeconds, "encode_ms", time.Since(started).Milliseconds(), "bytes", len(raw))
	} else {
		if WriteOpusRecordings {
			slog.Info("recording stored as WAV", "audio_key", key, "sample_rate", combined.SampleRate)
		}
		raw = WAV(combined)
	}
	// Encoding can wait for capacity. Recheck cancellation and shared-job
	// ownership immediately before publishing either media or metadata.
	if err := ctx.Err(); err != nil {
		return Asset{}, err
	}
	if err := m.checkClaimFences(ctx); err != nil {
		return Asset{}, err
	}
	asset.Path = asset.MediaPath(m.Dir)
	if err := atomicFile(asset.Path, raw); err != nil {
		return Asset{}, err
	}
	raw, _ = json.Marshal(asset)
	if err := atomicFile(filepath.Join(m.Dir, key+".json"), raw); err != nil {
		return Asset{}, err
	}
	return asset, nil
}

// encodeSlots keeps CPU-heavy encoding to one recording per process. Waiting
// and active encodes observe the shared recording job's cancellation lifetime.
var encodeSlots = make(chan struct{}, 1)

func encodeMP4(ctx context.Context, part providers.Audio) ([]byte, error) {
	select {
	case encodeSlots <- struct{}{}:
		defer func() { <-encodeSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	packets, preSkip, err := opus.EncodeContext(ctx, part, opus.SpeechSettings())
	if err != nil {
		return nil, err
	}
	samples48k := len(part.PCM) / (2 * part.Channels) * (48000 / part.SampleRate)
	return muxOpusMP4(packets, part.SampleRate, part.Channels, preSkip, samples48k)
}

func monoPCM(part providers.Audio) providers.Audio {
	if part.Channels == 1 {
		return part
	}
	mono := make([]byte, len(part.PCM)/2)
	for i := 0; i < len(mono)/2; i++ {
		left := int32(int16(binary.LittleEndian.Uint16(part.PCM[i*4:])))
		right := int32(int16(binary.LittleEndian.Uint16(part.PCM[i*4+2:])))
		binary.LittleEndian.PutUint16(mono[i*2:], uint16(int16((left+right)/2)))
	}
	return providers.Audio{PCM: mono, SampleRate: part.SampleRate, Channels: 1}
}

func readPCM(asset Asset) (providers.Audio, error) {
	file, err := os.Open(asset.Path)
	if err != nil {
		return providers.Audio{}, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return providers.Audio{}, err
	}
	if stat.Size() > opus.MaxPCMBytes+44 || !stat.Mode().IsRegular() {
		return providers.Audio{}, fmt.Errorf("recording exceeds the local size limit")
	}
	raw, err := io.ReadAll(io.LimitReader(file, opus.MaxPCMBytes+45))
	if err != nil {
		return providers.Audio{}, err
	}
	if len(raw) > opus.MaxPCMBytes+44 {
		return providers.Audio{}, fmt.Errorf("recording exceeds the local size limit")
	}
	switch asset.Format {
	case "":
		return providers.DecodeWAV(raw)
	case "opus":
		value, err := demuxOpusMP4(raw)
		if err != nil {
			return providers.Audio{}, err
		}
		return opus.Decode(value.Packets, value.InputRate, value.Channels, value.PreSkip, value.Samples48k/(48000/value.InputRate))
	default:
		return providers.Audio{}, fmt.Errorf("unsupported recording format %q", asset.Format)
	}
}

// Distinct legacy conversations can share one utterance. Their outer recording
// keys differ, so that paid turn needs its own claim as well as the local mutex.
func (m *Manager) renderTurn(ctx context.Context, key string, request providers.SpeechRequest) (providers.Audio, error) {
	return m.renderCachedSpeech(ctx, key, "speech-turn:"+key, func(work context.Context) (providers.Audio, error) {
		return m.SpeechProvider(work).Synthesize(work, request)
	})
}

// Keep successful PCM across retries; the shared claim also coalesces chunks
// reused by different immutable publications or different recording processes.
func (m *Manager) renderCachedSpeech(ctx context.Context, key, claimKey string, synthesize func(context.Context) (providers.Audio, error)) (providers.Audio, error) {
	part, err := m.loadTurn(key)
	if !errors.Is(err, os.ErrNotExist) {
		return part, err
	}
	_, err = m.sharedJob(ctx, claimKey, func(work context.Context) (recordingResult, error) {
		if _, err := m.loadTurn(key); err == nil {
			return recordingResult{}, nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return recordingResult{}, err
		}
		part, err := synthesize(work)
		if err == nil {
			err = validPCM(part)
		}
		if err == nil {
			err = m.checkClaimFences(work)
		}
		if err == nil {
			err = m.saveTurn(key, part)
		}
		return recordingResult{}, err
	})
	if err != nil {
		return providers.Audio{}, err
	}
	return m.loadTurn(key)
}

func validPCM(part providers.Audio) error {
	if part.SampleRate < 8000 || part.SampleRate > 96000 || part.Channels < 1 || part.Channels > 2 || len(part.PCM) == 0 || len(part.PCM)%(2*part.Channels) != 0 {
		return fmt.Errorf("speech provider returned invalid 16-bit PCM")
	}
	return nil
}
func (m *Manager) loadTurn(key string) (providers.Audio, error) {
	raw, err := os.ReadFile(filepath.Join(m.Dir, "turns", key+".pcm.json"))
	if err != nil {
		return providers.Audio{}, err
	}
	var part providers.Audio
	err = json.Unmarshal(raw, &part)
	return part, err
}
func (m *Manager) saveTurn(key string, part providers.Audio) error {
	raw, err := json.Marshal(part)
	if err != nil {
		return err
	}
	return atomicFile(filepath.Join(m.Dir, "turns", key+".pcm.json"), raw)
}
func atomicFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".render-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// WAV wraps little-endian signed 16-bit interleaved PCM in a standard RIFF header.
func WAV(part providers.Audio) []byte {
	var out bytes.Buffer
	out.WriteString("RIFF")
	binary.Write(&out, binary.LittleEndian, uint32(36+len(part.PCM)))
	out.WriteString("WAVEfmt ")
	binary.Write(&out, binary.LittleEndian, uint32(16))
	binary.Write(&out, binary.LittleEndian, uint16(1))
	binary.Write(&out, binary.LittleEndian, uint16(part.Channels))
	binary.Write(&out, binary.LittleEndian, uint32(part.SampleRate))
	binary.Write(&out, binary.LittleEndian, uint32(part.SampleRate*part.Channels*2))
	binary.Write(&out, binary.LittleEndian, uint16(part.Channels*2))
	binary.Write(&out, binary.LittleEndian, uint16(16))
	out.WriteString("data")
	binary.Write(&out, binary.LittleEndian, uint32(len(part.PCM)))
	out.Write(part.PCM)
	return out.Bytes()
}
