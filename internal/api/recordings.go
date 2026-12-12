package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/usage"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) renderSegment(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(s.pinModels(r.Context()))
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	segment, err := s.Store.Segment(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	channelID, ok := s.segmentChannel(w, r, segment)
	if !ok {
		return
	}
	if _, err := s.Audio.SegmentAsset(segment, s.segmentCast(segment)); !s.allowRecordingPreparation(w, r, channelID, err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	asset, err := s.Audio.RenderSegment(usage.WithScope(ctx, channelID, segment.ID, "story_audio"), segment, s.segmentCast(segment))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.recheckAccess(w, r, channelID, false) {
		return
	}
	if !s.requireStationSegment(w, r, channelID, segment.ID) {
		return
	}
	writeJSON(w, 200, map[string]any{"audio": asset, "url": recordingURL("/v1/segments/"+segment.ID+"/audio", asset)})
}
func (s *Server) renderShow(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(s.pinModels(r.Context()))
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	show, err := s.Store.Show(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.requireShow(w, r, show) {
		return
	}
	if _, err := s.Audio.ShowAsset(show, s.showCast(show)); !s.allowRecordingPreparation(w, r, show.ChannelID, err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	asset, err := s.Audio.RenderShow(usage.WithScope(ctx, show.ChannelID, show.ID, "show_audio"), show, s.Store, s.showCast(show))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.recheckAccess(w, r, show.ChannelID, false) {
		return
	}
	if !s.requireShow(w, r, show) {
		return
	}
	writeJSON(w, 200, map[string]any{"audio": asset, "url": recordingURL("/v1/shows/"+show.ID+"/audio", asset)})
}

func recordingURL(path string, asset audio.Asset) string { return path + "?key=" + asset.Key }

func recordingKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := r.URL.Query().Get("key")
	if key != "" && !transitionCacheKey.MatchString(key) {
		apiError(w, 400, "invalid_recording", "Use the immutable recording key returned by preparation.")
		return "", false
	}
	return key, true
}
func serveAudio(w http.ResponseWriter, r *http.Request, asset audio.Asset, cache func(http.ResponseWriter, *http.Request, audio.Asset)) {
	w.Header().Set("Content-Type", asset.ContentType())
	cache(w, r, asset)
	http.ServeFile(w, r, asset.Path)
}

// recordingCache marks responses derived from one immutable recording.
func recordingCache(w http.ResponseWriter, r *http.Request, asset audio.Asset) {
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if _, ok := auth.FromContext(r.Context()); ok {
		// A warmed browser cache must revalidate current account/station access.
		// Downloaded or already-buffered bytes cannot be recalled by the server.
		w.Header().Set("Cache-Control", "private, no-cache, must-revalidate")
	}
	w.Header().Set("ETag", asset.ETag())
}

// segmentVoiceMap describes a story recording's loudness and turn timing for
// the stage visualizer, under the same access rules as the recording itself.
func (s *Server) segmentVoiceMap(w http.ResponseWriter, r *http.Request) {
	key, ok := recordingKey(w, r)
	if !ok {
		return
	}
	segment, err := s.Store.Segment(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if _, ok := s.segmentChannel(w, r, segment); !ok {
		return
	}
	asset, err := s.Audio.SegmentAssetContext(r.Context(), segment, s.segmentCast(segment), key)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.serveVoiceMap(w, r, asset, segment.Turns, recordingCache)
}

// serveVoiceMap writes one recording's voice map with the caching its
// recording route uses, so the map is never readable longer than the audio.
func (s *Server) serveVoiceMap(w http.ResponseWriter, r *http.Request, asset audio.Asset, turns []domain.Turn, cache func(http.ResponseWriter, *http.Request, audio.Asset)) {
	value, err := s.Audio.VoiceMap(asset, turns)
	if err != nil {
		s.fail(w, err)
		return
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	cache(w, r, asset)
	// ServeContent answers revalidation with 304, like the recording itself.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(encoded))
}
func (s *Server) segmentAudio(w http.ResponseWriter, r *http.Request) {
	key, ok := recordingKey(w, r)
	if !ok {
		return
	}
	segment, err := s.Store.Segment(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if _, ok := s.segmentChannel(w, r, segment); !ok {
		return
	}
	asset, err := s.Audio.SegmentAssetContext(r.Context(), segment, s.segmentCast(segment), key)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Location", recordingURL(r.URL.Path, asset))
	serveAudio(w, r, asset, recordingCache)
}
func (s *Server) showAudio(w http.ResponseWriter, r *http.Request) {
	key, ok := recordingKey(w, r)
	if !ok {
		return
	}
	show, err := s.Store.Show(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.requireShow(w, r, show) {
		return
	}
	asset, err := s.Audio.ShowAssetContext(r.Context(), show, s.showCast(show), key)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Location", recordingURL(r.URL.Path, asset))
	serveAudio(w, r, asset, recordingCache)
}

// A transition is show-specific audio, kept outside the standalone story body.
func (s *Server) bridgeRecording(w http.ResponseWriter, r *http.Request, render bool) {
	r = r.WithContext(s.pinModels(r.Context()))
	if render {
		var body struct{}
		if !decode(w, r, &body) {
			return
		}
	}
	show, err := s.Store.Show(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.requireShow(w, r, show) {
		return
	}
	position, err := strconv.Atoi(r.PathValue("position"))
	if err != nil || position < 0 || position >= len(show.Items) || len(show.Items[position].BridgeAfter) == 0 {
		apiError(w, 404, "not_found", "This transition does not exist")
		return
	}
	bridge := domain.Segment{ID: domain.Hash("bridge", show.ID, fmt.Sprint(position)), Turns: show.Items[position].BridgeAfter}
	if !render {
		key, ok := recordingKey(w, r)
		if !ok {
			return
		}
		asset, err := s.Audio.SegmentAssetContext(r.Context(), bridge, s.showCast(show), key)
		if err != nil {
			s.fail(w, err)
			return
		}
		w.Header().Set("Content-Location", recordingURL(r.URL.Path, asset))
		serveAudio(w, r, asset, recordingCache)
		return
	}
	if _, err := s.Audio.SegmentAsset(bridge, s.showCast(show)); !s.allowRecordingPreparation(w, r, show.ChannelID, err) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	asset, err := s.Audio.RenderSegment(usage.WithScope(ctx, show.ChannelID, bridge.ID, "transition_audio"), bridge, s.showCast(show))
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.recheckAccess(w, r, show.ChannelID, false) {
		return
	}
	if !s.requireShow(w, r, show) {
		return
	}
	writeJSON(w, 200, map[string]any{"audio": asset, "url": recordingURL(r.URL.Path, asset)})
}

// Complete authorized caches remain readable on downgrade. Any other cache
// failure must either stop here or pass the current owner's production policy.
func (s *Server) allowRecordingPreparation(w http.ResponseWriter, r *http.Request, station string, cacheErr error) bool {
	if cacheErr == nil {
		return true
	}
	if !errors.Is(cacheErr, audio.ErrNotReady) {
		s.fail(w, cacheErr)
		return false
	}
	return s.requireStationProduction(w, r, station)
}
func (s *Server) renderBridge(w http.ResponseWriter, r *http.Request) { s.bridgeRecording(w, r, true) }
func (s *Server) bridgeAudio(w http.ResponseWriter, r *http.Request)  { s.bridgeRecording(w, r, false) }

func (s *Server) segmentCast(segment domain.Segment) []domain.Host {
	if len(segment.Hosts) > 0 {
		return segment.Hosts
	}
	id := segment.ChannelID
	if id == "" {
		id, _ = s.Store.SegmentChannel(context.Background(), segment.ID)
	}
	if id != "" {
		if producer, err := s.channelProducer(context.Background(), id); err == nil {
			return producer.SnapshotChannel().Hosts
		}
	}
	return s.Producer.SnapshotChannel().Hosts
}
func (s *Server) showCast(show domain.Show) []domain.Host {
	if len(show.Hosts) > 0 {
		return show.Hosts
	}
	if producer, err := s.channelProducer(context.Background(), show.ChannelID); err == nil {
		return producer.SnapshotChannel().Hosts
	}
	return s.Producer.SnapshotChannel().Hosts
}
