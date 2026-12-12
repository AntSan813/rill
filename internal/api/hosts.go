package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

type hostVoice struct {
	ID          string  `json:"id"`
	Voice       string  `json:"voice"`
	Delivery    string  `json:"delivery"`
	Name        *string `json:"name,omitempty"`
	Personality *string `json:"personality,omitempty"`
	Role        *string `json:"role,omitempty"`
}

var validVoiceID = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)

func (s *Server) voices(w http.ResponseWriter, r *http.Request) {
	speech := s.Audio.SpeechProvider(s.pinModels(r.Context()))
	writeJSON(w, 200, map[string]any{"voices": providers.Voices(speech), "auditions_available": speech.Info().Mode != "unavailable"})
}

func (s *Server) voiceHosts(ctx context.Context, channel domain.Channel, edits []hostVoice, all bool) ([]domain.Host, error) {
	if len(edits) == 0 || (all && len(edits) != len(channel.Hosts)) || (!all && len(edits) > 2) {
		return nil, fmt.Errorf("Choose the station's hosts")
	}
	known := map[string]domain.Host{}
	for _, host := range channel.Hosts {
		known[host.ID] = host
	}
	catalog := providers.Voices(s.Audio.SpeechProvider(ctx))
	voices := map[string]bool{}
	for _, voice := range catalog {
		voices[voice.ID] = true
	}
	result := []domain.Host{}
	seen := map[string]bool{}
	for _, edit := range edits {
		host, ok := known[edit.ID]
		if !ok || seen[edit.ID] {
			return nil, fmt.Errorf("Choose each station host exactly once")
		}
		seen[edit.ID] = true
		voice := strings.TrimSpace(edit.Voice)
		delivery := strings.TrimSpace(edit.Delivery)
		if !validVoiceID.MatchString(voice) || (len(catalog) > 0 && !voices[voice]) {
			return nil, fmt.Errorf("Choose a voice available for this station")
		}
		if len([]rune(delivery)) > 400 {
			return nil, fmt.Errorf("Keep delivery instructions under 400 characters")
		}
		host.Voice = voice
		host.Delivery = delivery
		if edit.Name != nil {
			host.Name = strings.TrimSpace(*edit.Name)
		}
		if edit.Personality != nil {
			host.Personality = strings.TrimSpace(*edit.Personality)
		}
		if edit.Role != nil {
			host.Role = strings.TrimSpace(*edit.Role)
		}
		if host.Name == "" || len([]rune(host.Name)) > 60 || host.Personality == "" || len([]rune(host.Personality)) > 1600 || host.Role == "" || len([]rune(host.Role)) > 60 {
			return nil, fmt.Errorf("Give each host a name up to 60 characters, a personality up to 1,600 characters, and a role up to 60 characters")
		}
		result = append(result, host)
	}
	if all {
		// Preserve the editorial cast order even when the request is reordered.
		byID := map[string]domain.Host{}
		for _, host := range result {
			byID[host.ID] = host
		}
		result = []domain.Host{}
		for _, host := range channel.Hosts {
			result = append(result, byID[host.ID])
		}
	}
	return result, nil
}

func (s *Server) updateHosts(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if !s.requirePlan(w, r, plans.HostControls) {
		return
	}
	var body struct {
		SettingsVersion int         `json:"settings_version"`
		Hosts           []hostVoice `json:"hosts"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	channel := producer.SnapshotChannel()
	if body.SettingsVersion != channel.SettingsVersion {
		apiError(w, 409, "settings_changed", "The voices changed in another window. Reload the current settings before saving.")
		return
	}
	if body.SettingsVersion < 1 {
		apiError(w, 400, "invalid_settings", "Load the station settings before saving.")
		return
	}
	hosts, err := s.voiceHosts(r.Context(), channel, body.Hosts, true)
	if err != nil {
		apiError(w, 400, "invalid_hosts", err.Error())
		return
	}
	if domain.JSONHash(hosts) == domain.JSONHash(channel.Hosts) {
		s.writeChannel(w, r, 200, channel)
		return
	}
	channel.Hosts = hosts
	channel.UpdatedAt = s.now()
	channel, err = s.Store.SaveChannel(r.Context(), channel, body.SettingsVersion)
	if errors.Is(err, store.ErrConflict) {
		apiError(w, 409, "settings_changed", "The voices changed in another window. Reload the current settings before saving.")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	producer.SetChannel(channel)
	s.writeChannel(w, r, 200, channel)
}

func auditionTurns(channel domain.Channel, hosts []domain.Host) []domain.Turn {
	if len(hosts) == 1 {
		return []domain.Turn{{HostID: hosts[0].ID, Kind: "commentary", SourceIDs: []string{}, Text: fmt.Sprintf("Hi, I'm %s. You're listening to %s. A little context, a useful question, and room to be curious. Let's get into the next story.", hosts[0].Name, channel.Name)}}
	}
	return []domain.Turn{
		{HostID: hosts[0].ID, Kind: "commentary", SourceIDs: []string{}, Text: fmt.Sprintf("You're listening to %s. I'm %s, and this is %s. Ready to make sense of what's happening?", channel.Name, hosts[0].Name, hosts[1].Name)},
		{HostID: hosts[1].ID, Kind: "commentary", SourceIDs: []string{}, Text: "Always. Though I'd settle for making sense of one thing at a time. Keeping up shouldn't feel like homework."},
		{HostID: hosts[0].ID, Kind: "commentary", SourceIDs: []string{}, Text: "Exactly. A little context, a good question, and room to be curious. Let's get into it."},
	}
}

func (s *Server) audition(w http.ResponseWriter, r *http.Request) {
	r = r.WithContext(s.pinModels(r.Context()))
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if !s.requirePlan(w, r, plans.HostControls) {
		return
	}
	var body struct {
		Hosts []hostVoice `json:"hosts"`
	}
	if !decode(w, r, &body) {
		return
	}
	channel := producer.SnapshotChannel()
	hosts, err := s.voiceHosts(r.Context(), channel, body.Hosts, false)
	if err != nil {
		apiError(w, 400, "invalid_hosts", err.Error())
		return
	}
	turns := auditionTurns(channel, hosts)
	segment := domain.Segment{ID: domain.Hash("voice-audition-v1", channel.ID, domain.JSONHash(turns), s.Audio.SpeechProvider(r.Context()).Info().Fingerprint()), Turns: turns}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	asset, err := s.Audio.RenderSegment(usage.WithScope(ctx, channel.ID, segment.ID, "voice_audition"), segment, hosts)
	if err != nil {
		s.fail(w, err)
		return
	}
	if !s.recheckAccess(w, r, channel.ID, true) {
		return
	}
	if principal, ok := auth.FromContext(r.Context()); ok {
		if err := s.Store.GrantAudition(r.Context(), asset.Key, principal.AccountID, channel.ID); err != nil {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, 200, map[string]any{"audio": asset, "url": "/v1/voice-auditions/" + asset.Key + "/audio", "hosts": hosts, "turns": turns, "description": "Human-scripted voice audition"})
}

func (s *Server) auditionAudio(w http.ResponseWriter, r *http.Request) {
	if principal, ok := auth.FromContext(r.Context()); ok {
		channels, err := s.Store.AuditionChannels(r.Context(), r.PathValue("id"), principal.AccountID)
		if err != nil {
			s.fail(w, err)
			return
		}
		allowed := false
		for _, id := range channels {
			channel, err := s.Store.Channel(r.Context(), id)
			if err != nil {
				continue
			}
			if s.channelVisible(channel, principal.ListenerID) && s.channelEditable(channel, principal.ListenerID, r) {
				allowed = true
				break
			}
		}
		if !allowed {
			apiError(w, 404, "not_found", "This voice audition is unavailable.")
			return
		}
	}
	asset, err := s.Audio.CachedAsset(r.PathValue("id"))
	if err != nil {
		apiError(w, 404, "not_found", "This voice audition is unavailable.")
		return
	}
	serveAudio(w, r, asset, recordingCache)
}
