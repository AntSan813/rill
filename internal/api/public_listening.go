package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/advertising"
	"github.com/AntSan813/rill/internal/audio"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

const publicRecordingLimit = 40

type publicHost struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type publicStation struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Description   string       `json:"description"`
	Hosts         []publicHost `json:"hosts"`
	RecordedCount int          `json:"recorded_count"`
}

type publicTranscriptTurn struct {
	HostID  string `json:"host_id"`
	Speaker string `json:"speaker"`
	Text    string `json:"text"`
}

type publicReference struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type publicSegment struct {
	ID              string                 `json:"id"`
	StoryID         string                 `json:"story_id"`
	Title           string                 `json:"title"`
	Summary         string                 `json:"summary"`
	PublishedAt     time.Time              `json:"published_at"`
	DurationSeconds float64                `json:"duration_seconds"`
	AudioURL        string                 `json:"audio_url"`
	Hosts           []publicHost           `json:"hosts"`
	Transcript      []publicTranscriptTurn `json:"transcript"`
	Sources         []publicReference      `json:"sources"`
	Writer          string                 `json:"writer"`
	Review          string                 `json:"review"`
	AudioProvider   domain.ProviderInfo    `json:"audio_provider"`
}

type publicStationDetail struct {
	Station  publicStation   `json:"station"`
	Segments []publicSegment `json:"segments"`
}

func (s *Server) registerPublicListeningRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/public/stations", s.publicStations)
	mux.HandleFunc("GET /v1/public/stations/{station}", s.publicStation)
	mux.HandleFunc("GET /v1/public/stations/{station}/segments/{segment}", s.publicSegment)
	mux.HandleFunc("GET /v1/public/stations/{station}/segments/{segment}/audio", s.publicSegmentAudio)
	mux.HandleFunc("GET /v1/public/stations/{station}/segments/{segment}/voice-map", s.publicSegmentVoiceMap)
	mux.HandleFunc("GET /v1/public/ad-policy", s.publicAdPolicy)
	mux.HandleFunc("POST /v1/public/plays", s.publicPlay)
	mux.HandleFunc("POST /v1/public/client-errors", s.publicClientErrors)
}

// A precise allowlist keeps all preparation, account, source and listener
// routes under invited authentication. Anonymous telemetry writes do not widen access. A public response never uses
// cookies, prototype headers or a signed-in principal to widen its audience.
func publicListeningRoute(r *http.Request) bool {
	if r.Method == http.MethodPost {
		return r.URL.Path == "/v1/public/plays" || r.URL.Path == "/v1/public/client-errors" || r.URL.Path == "/v1/public/sponsor-plays"
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) == 4 && parts[0] == "v1" && parts[1] == "sponsor-spots" && parts[2] != "" && parts[3] == "audio" {
		return true
	}
	if r.URL.Path == "/v1/public/stations" || r.URL.Path == "/v1/public/ad-policy" {
		return true
	}
	if len(parts) != 4 && len(parts) != 6 && len(parts) != 7 {
		return false
	}
	if parts[0] != "v1" || parts[1] != "public" || parts[2] != "stations" || parts[3] == "" {
		return false
	}
	return len(parts) == 4 || parts[4] == "segments" && parts[5] != "" && (len(parts) == 6 || parts[6] == "audio" || parts[6] == "voice-map")
}

func publicCast(hosts []domain.Host) []publicHost {
	values := make([]publicHost, 0, len(hosts))
	for _, host := range hosts {
		values = append(values, publicHost{ID: host.ID, Name: host.Name})
	}
	return values
}

func (s *Server) publicChannel(ctx context.Context, id string) (domain.Channel, error) {
	value, err := s.Store.Channel(ctx, id)
	// Community sharing predates anonymous listening. Preserve its invited
	// audience until an owner can explicitly opt into public web publication.
	if err == nil && (value.DeletedAt != nil || value.Visibility != "public") {
		err = store.ErrNotFound
	}
	return value, err
}

func (s *Server) publicRecording(ctx context.Context, stationID, segmentID, key string) (domain.Segment, audio.Asset, []domain.Host, error) {
	if _, err := s.publicChannel(ctx, stationID); err != nil {
		return domain.Segment{}, audio.Asset{}, nil, err
	}
	allowed, err := s.canReadStationSegment(ctx, stationID, segmentID, "", false)
	if err != nil {
		return domain.Segment{}, audio.Asset{}, nil, err
	}
	if !allowed || s.Audio == nil {
		return domain.Segment{}, audio.Asset{}, nil, store.ErrNotFound
	}
	segment, show, err := s.Store.PublishedStationSegment(ctx, stationID, segmentID)
	if err != nil {
		return segment, audio.Asset{}, nil, err
	}
	hosts := segment.Hosts
	if len(hosts) == 0 {
		hosts = show.Hosts
	}
	// A mutable station cast cannot establish an old recording's identity.
	if len(hosts) == 0 {
		return segment, audio.Asset{}, nil, store.ErrNotFound
	}
	asset, err := s.Audio.SegmentAssetContext(ctx, segment, hosts, key)
	if errors.Is(err, audio.ErrNotReady) {
		err = store.ErrNotFound
	}
	return segment, asset, hosts, err
}

func (s *Server) publicSegmentView(ctx context.Context, stationID, segmentID string) (publicSegment, error) {
	segment, asset, cast, err := s.publicRecording(ctx, stationID, segmentID, "")
	if err != nil {
		return publicSegment{}, err
	}
	story, err := s.publicationSnapshot(ctx, segment)
	if err != nil {
		return publicSegment{}, err
	}
	value := publicSegment{ID: segment.ID, StoryID: segment.StoryID, Title: segment.Title, Summary: story.Summary, PublishedAt: segment.CreatedAt,
		DurationSeconds: asset.DurationSeconds, AudioURL: recordingURL("/v1/public/stations/"+url.PathEscape(stationID)+"/segments/"+url.PathEscape(segment.ID)+"/audio", asset),
		Hosts: publicCast(cast), Transcript: []publicTranscriptTurn{}, Sources: []publicReference{}, Writer: segment.Writer, Review: segment.Review,
		AudioProvider: domain.ProviderInfo{Name: asset.Provider.Name, Model: asset.Provider.Model, Mode: asset.Provider.Mode}}
	names := map[string]string{}
	for _, host := range cast {
		names[host.ID] = host.Name
	}
	for _, turn := range segment.Turns {
		value.Transcript = append(value.Transcript, publicTranscriptTurn{HostID: turn.HostID, Speaker: names[turn.HostID], Text: turn.Text})
	}
	seen := map[string]bool{}
	add := func(title, rawURL string) {
		link, err := domain.PublicReferenceURL(rawURL)
		if err == nil && !seen[link] {
			value.Sources = append(value.Sources, publicReference{Title: title, URL: link})
			seen[link] = true
		}
	}
	for _, source := range segment.Sources {
		add(source.Title, source.URL)
	}
	for _, reference := range segment.References {
		add(reference.Title, reference.URL)
	}
	for _, document := range segment.StoryReferences {
		for _, reference := range document.References {
			add(reference.Title, reference.URL)
		}
	}
	return value, nil
}

func (s *Server) publicStationView(ctx context.Context, stationID string) (publicStationDetail, error) {
	channel, err := s.publicChannel(ctx, stationID)
	if err != nil {
		return publicStationDetail{}, err
	}
	value := publicStationDetail{Station: publicStation{ID: channel.ID, Name: channel.Name, Description: channel.Description, Hosts: publicCast(channel.Hosts)}, Segments: []publicSegment{}}
	candidates, err := s.Store.RecentStationSegments(ctx, channel.ID, 200)
	if err != nil {
		return value, err
	}
	for _, candidate := range candidates {
		segment, err := s.publicSegmentView(ctx, channel.ID, candidate.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return value, err
		}
		value.Segments = append(value.Segments, segment)
		if len(value.Segments) == publicRecordingLimit {
			break
		}
	}
	value.Station.RecordedCount = len(value.Segments)
	return value, nil
}

func (s *Server) publicCatalog(ctx context.Context) ([]publicStationDetail, error) {
	channels, err := s.Store.Channels(ctx)
	if err != nil {
		return nil, err
	}
	values := []publicStationDetail{}
	checked := 0
	for _, channel := range channels {
		if channel.Visibility != "public" {
			continue
		}
		checked++
		if checked > 64 {
			break
		}
		value, err := s.publicStationView(ctx, channel.ID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if value.Station.RecordedCount != 0 {
			values = append(values, value)
		}
		if len(values) == 24 {
			break
		}
	}
	return values, nil
}

func (s *Server) publicStations(w http.ResponseWriter, r *http.Request) {
	values, err := s.publicCatalog(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	stations := []publicStation{}
	for _, value := range values {
		stations = append(stations, value.Station)
	}
	writeJSON(w, http.StatusOK, struct {
		Stations []publicStation `json:"stations"`
	}{stations})
}

func (s *Server) publicStation(w http.ResponseWriter, r *http.Request) {
	value, err := s.publicStationView(r.Context(), r.PathValue("station"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) publicSegmentAudio(w http.ResponseWriter, r *http.Request) {
	key, ok := recordingKey(w, r)
	if !ok {
		return
	}
	_, asset, _, err := s.publicRecording(r.Context(), r.PathValue("station"), r.PathValue("segment"), key)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Location", recordingURL(r.URL.Path, asset))
	serveAudio(w, r, asset, publicRecordingCache)
}

// publicRecordingCache makes anonymous reads derived from a recording
// revalidate the same live access rules as metadata, including HEAD, Range
// and conditional reads after withdrawal or revocation.
func publicRecordingCache(w http.ResponseWriter, _ *http.Request, asset audio.Asset) {
	w.Header().Set("Cache-Control", "private, no-cache, must-revalidate")
	w.Header().Set("ETag", asset.ETag())
}

// publicSegmentVoiceMap lets an anonymous stage follow a public recording's
// measured loudness and turn timing, under the recording's own access rules.
func (s *Server) publicSegmentVoiceMap(w http.ResponseWriter, r *http.Request) {
	key, ok := recordingKey(w, r)
	if !ok {
		return
	}
	segment, asset, _, err := s.publicRecording(r.Context(), r.PathValue("station"), r.PathValue("segment"), key)
	if err != nil {
		s.fail(w, err)
		return
	}
	s.serveVoiceMap(w, r, asset, segment.Turns, publicRecordingCache)
}

func (s *Server) publicSegment(w http.ResponseWriter, r *http.Request) {
	value, err := s.publicSegmentView(r.Context(), r.PathValue("station"), r.PathValue("segment"))
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Segment publicSegment `json:"segment"`
	}{value})
}

func (s *Server) publicAdPolicy(w http.ResponseWriter, r *http.Request) {
	if s.Auth != nil {
		session, err := s.Auth.Resolve(r)
		if err == nil {
			value, err := s.Store.ListenerAdvertisingPolicy(r.Context(), session.Principal.AccountID, s.now())
			if err != nil {
				s.advertisingError(w, err)
				return
			}
			if !s.attachSponsorSpots(w, r, &value) {
				return
			}
			writeJSON(w, http.StatusOK, value)
			return
		}
		if !errors.Is(err, auth.ErrUnauthorized) {
			s.advertisingError(w, err)
			return
		}
	}
	settings, err := s.Store.AdvertisingSettings(r.Context())
	if err != nil {
		s.advertisingError(w, err)
		return
	}
	if s.Auth == nil {
		writeJSON(w, http.StatusOK, advertising.LocalPolicy(settings))
		return
	}
	value, err := advertising.Resolve(settings, plans.Free)
	if err != nil {
		s.advertisingError(w, err)
		return
	}
	if !s.attachSponsorSpots(w, r, &value) {
		return
	}
	writeJSON(w, http.StatusOK, value)
}
