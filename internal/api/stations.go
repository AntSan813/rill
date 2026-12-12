package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

// These headers identify an actor in the trusted local prototype. They are not
// credentials and must be replaced by authenticated accounts before public use.
func (s *Server) listenerActor(w http.ResponseWriter, r *http.Request) (string, bool) {
	if auth.IsOperator(r.Context()) {
		return auth.OperatorID, true
	}
	if s.Auth != nil {
		if principal, ok := auth.FromContext(r.Context()); ok {
			return principal.ListenerID, true
		}
		apiError(w, 401, "authentication_required", "Sign in with an invited account.")
		return "", false
	}
	actor := requestActor(r)
	if actor != "" && (!listenerID.MatchString(actor) || actor == "system") {
		apiError(w, 400, "invalid_listener", "Use a local listener ID of 1–80 letters, numbers, underscores or hyphens.")
		return "", false
	}
	return actor, true
}

func localAdmin(r *http.Request) bool {
	if principal, ok := auth.FromContext(r.Context()); ok {
		return principal.IsAdmin()
	}
	return r.Header.Get("X-FinalFM-Admin") == "true"
}

func (s *Server) channelVisible(channel domain.Channel, actor string) bool {
	return channel.DeletedAt == nil && (channel.OwnerID == "system" || channel.Visibility == "public" || channel.Visibility == "community" || channel.OwnerID != "" && channel.OwnerID == actor)
}

func (s *Server) channelEditable(channel domain.Channel, actor string, r *http.Request) bool {
	return localAdmin(r) || channel.OwnerID != "system" && actor != "" && channel.OwnerID == actor || s.Auth == nil && actor == "" && channel.ID == s.Producer.SnapshotChannel().ID
}

type stationResponse struct {
	domain.Channel
	Category              string                      `json:"category"`
	Owned                 bool                        `json:"owned"`
	CanEdit               bool                        `json:"can_edit"`
	ProducerBrief         *domain.ProducerBrief       `json:"producer_brief,omitempty"`
	ProducerBriefRevision *int                        `json:"producer_brief_revision,omitempty"`
	ProducerBriefStatus   *domain.ProducerBriefStatus `json:"producer_brief_status,omitempty"`
}

func (s *Server) stationResponse(channel domain.Channel, r *http.Request) stationResponse {
	actor := requestActor(r)
	owned := actor != "" && channel.OwnerID != "system" && actor == channel.OwnerID
	category := "community"
	if channel.OwnerID == "system" || channel.Visibility == "public" {
		category = "public"
	} else if owned {
		category = "my"
	}
	editable := s.channelEditable(channel, actor, r)
	briefAccessible := canAccessProducerBrief(channel, actor, localAdmin(r))
	if s.Auth != nil {
		// Account IDs are internal. Cohort station discovery exposes ownership
		// capability, never another person's login/legacy identity.
		channel.OwnerID = ""
		if !editable {
			// Station publication sharing does not share acquisition settings.
			channel.SourceIDs, channel.TopicIDs, channel.Curation = nil, nil, nil
			channel.Brief, channel.WritingInstructions = "", ""
		}
	}
	response := stationResponse{Channel: channel, Category: category, Owned: owned, CanEdit: editable}
	if briefAccessible {
		brief, _ := channel.EffectiveProducerBrief()
		status := channel.ProducerBriefStatus()
		revision := channel.ProducerBriefRevision
		response.ProducerBrief, response.ProducerBriefRevision, response.ProducerBriefStatus = &brief, &revision, &status
	} else {
		response.Channel.ProducerBrief, response.Channel.ProducerBriefRevision = nil, 0
	}
	return response
}

func (s *Server) writeChannel(w http.ResponseWriter, r *http.Request, status int, channel domain.Channel) {
	writeJSON(w, status, s.stationResponse(channel, r))
}

func (s *Server) channelProducer(ctx context.Context, id string) (*editorial.Producer, error) {
	channel, err := s.Store.Channel(ctx, id)
	if err != nil {
		return nil, err
	}
	if id == s.Producer.SnapshotChannel().ID {
		s.Producer.RefreshChannel(channel)
		return s.Producer, nil
	}
	s.stationMu.Lock()
	defer s.stationMu.Unlock()
	if producer := s.stationProducers[id]; producer != nil {
		producer.RefreshChannel(channel)
		return producer, nil
	}
	producer := &editorial.Producer{Store: s.Producer.Store, Text: s.Producer.Text, Models: s.Producer.Models, Memory: s.Producer.Memory, Channel: channel, Now: s.Producer.Now, Observe: s.Producer.Observe, Admission: s.Producer.Admission, Articles: s.Producer.Articles, JudgeTextProvider: s.Producer.JudgeTextProvider, JudgePromptIdentity: s.Producer.JudgePromptIdentity}
	if s.stationProducers == nil {
		s.stationProducers = map[string]*editorial.Producer{}
	}
	s.stationProducers[id] = producer
	return producer, nil
}

func (s *Server) requestChannel(w http.ResponseWriter, r *http.Request, id string, edit bool) (*editorial.Producer, bool) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return nil, false
	}
	actor = requestActor(r)
	producer, err := s.channelProducer(r.Context(), id)
	if err != nil {
		s.fail(w, err)
		return nil, false
	}
	channel := producer.SnapshotChannel()
	if s.Auth != nil || auth.IsOperator(r.Context()) {
		// Check live sharing/ownership, even for a warmed producer/audio cache.
		channel, err = s.Store.Channel(r.Context(), id)
		if err != nil {
			s.fail(w, err)
			return nil, false
		}
	}
	// Administrator authority edits visible stations; it never reveals a private one.
	if !s.channelVisible(channel, actor) {
		apiError(w, 404, "not_found", "This station does not exist.")
		return nil, false
	}
	if edit && !s.channelEditable(channel, actor, r) {
		apiError(w, 403, "station_read_only", "Only the station's owner can edit it.")
		return nil, false
	}
	return producer, true
}

func (s *Server) channels(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	actor = requestActor(r)
	channels, err := s.Store.Channels(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	values := []stationResponse{}
	for _, channel := range channels {
		if s.channelVisible(channel, actor) {
			values = append(values, s.stationResponse(channel, r))
		}
	}
	writeJSON(w, 200, values)
}

func (s *Server) channel(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if ok {
		s.writeChannel(w, r, 200, producer.SnapshotChannel())
	}
}

func validateStationDetails(channel domain.Channel) error {
	if len([]rune(channel.Brief)) > 1000 || len([]rune(channel.WritingInstructions)) > 1000 {
		return fmt.Errorf("Station brief and writing instructions each allow up to 1000 characters.")
	}
	if channel.TransitionSound != nil && !domain.ValidTransitionSound(*channel.TransitionSound) {
		return fmt.Errorf("Choose an available transition sound, or null for the default.")
	}
	if channel.PlayerStyle != nil && !domain.ValidPlayerStyle(*channel.PlayerStyle) {
		return fmt.Errorf("Choose an available player style, or null for the default.")
	}
	if channel.PublicationMode != domain.PublicationAutomatic && channel.PublicationMode != domain.PublicationManual || channel.SourceMode != domain.SourcesCatalog && channel.SourceMode != domain.SourcesOriginalOnly && channel.SourceMode != domain.SourcesAgentSession {
		return fmt.Errorf("Choose automatic or manual publication, and catalog or original-only sources.")
	}
	if channel.AgentSessionStation() && (channel.Visibility != "private" || channel.ManualPublication() || channel.OwnerID == "system" || len(channel.SourceIDs) != 0 || len(channel.TopicIDs) != 0) {
		return fmt.Errorf("Agent-session stations retain private sharing and their dedicated automatic source.")
	}
	if channel.SourceMode == domain.SourcesOriginalOnly && (!channel.ManualPublication() || len(channel.SourceIDs) != 0 || len(channel.TopicIDs) != 0) {
		return fmt.Errorf("Original-only stations use manual publication and empty source/topic selections.")
	}
	if strings.TrimSpace(channel.Name) == "" || len([]rune(channel.Name)) > 100 || len([]rune(channel.Description)) > 800 {
		return fmt.Errorf("Give the station a name of 1–100 characters and a description up to 800 characters.")
	}
	if channel.OwnerID != "system" && channel.Visibility != "private" && channel.Visibility != "community" {
		return fmt.Errorf("Choose private or community sharing for your station.")
	}
	if channel.OwnerID == "system" && channel.Visibility != "public" {
		return fmt.Errorf("System stations remain public.")
	}
	return nil
}

func (s *Server) stationTopics(ctx context.Context, ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > 64 || len(domain.Unique(ids)) != len(ids) {
		return nil, fmt.Errorf("Choose at least one available topic, without duplicates.")
	}
	topics, err := s.Store.Topics(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]string{}
	for _, topic := range topics {
		if topic.Enabled {
			known[topic.ID] = topic.Name
		}
	}
	labels := []string{}
	for _, id := range ids {
		name, ok := known[id]
		if !ok {
			return nil, fmt.Errorf("Choose an available topic.")
		}
		labels = append(labels, name)
	}
	return labels, nil
}

func (s *Server) stationSources(ctx context.Context, owner string, ids []string) error {
	if len(ids) > 64 || len(domain.Unique(ids)) != len(ids) {
		return fmt.Errorf("Choose available sources, without duplicates.")
	}
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, source := range sources {
		if domain.SourceUsable(source, owner) {
			known[source.ID] = true
		}
	}
	for _, id := range ids {
		if !known[id] {
			return fmt.Errorf("Choose an available source.")
		}
	}
	return nil
}

func (s *Server) createChannel(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	if actor == "" {
		apiError(w, 400, "listener_required", "Provide your local listener ID to create a station.")
		return
	}
	if !s.requirePlan(w, r, plans.CreateStations) {
		return
	}
	var body struct {
		Name            string   `json:"name"`
		Description     string   `json:"description"`
		Visibility      string   `json:"visibility"`
		PublicationMode string   `json:"publication_mode"`
		SourceMode      string   `json:"source_mode"`
		TopicIDs        []string `json:"topic_ids"`
		SourceIDs       []string `json:"source_ids"`
	}
	if !decode(w, r, &body) {
		return
	}
	channel := s.Producer.SnapshotChannel()
	channel.PlayerStyle = nil
	channel.TransitionSound = nil
	channel.OwnerID, channel.Visibility = actor, body.Visibility
	if auth.IsOperator(r.Context()) {
		channel.OwnerID = "system"
		if channel.Visibility == "" {
			channel.Visibility = "public"
		}
	}
	channel.PublicationMode, channel.SourceMode = body.PublicationMode, body.SourceMode
	if channel.AgentSessionStation() {
		apiError(w, 400, "invalid_station", "Enable an agent-session source explicitly on an existing private original-only station.")
		return
	}
	if channel.PublicationMode == "" {
		channel.PublicationMode = domain.PublicationAutomatic
		if s.Auth != nil && !auth.IsOperator(r.Context()) {
			channel.PublicationMode = domain.PublicationManual
		}
	}
	if channel.SourceMode == "" {
		if s.Auth != nil && !auth.IsOperator(r.Context()) {
			apiError(w, 400, "invalid_station", "Choose catalog or original-only sources for your station.")
			return
		}
		channel.SourceMode = domain.SourcesCatalog
	}
	if s.Auth != nil && !auth.IsOperator(r.Context()) && channel.PublicationMode != domain.PublicationManual {
		apiError(w, 400, "invalid_station", "Invited creator stations use explicit manual publication.")
		return
	}
	// Validate against this creation request, not the template station's scope.
	channel.SourceIDs, channel.TopicIDs = append([]string{}, body.SourceIDs...), append([]string{}, body.TopicIDs...)
	if channel.SourceMode == domain.SourcesOriginalOnly {
		channel.PublicationMode = domain.PublicationManual
	}
	if channel.Visibility == "" {
		channel.Visibility = "private"
	}
	channel.Name, channel.Description = strings.TrimSpace(body.Name), strings.TrimSpace(body.Description)
	if err := validateStationDetails(channel); err != nil {
		apiError(w, 400, "invalid_station", err.Error())
		return
	}
	labels := []string{}
	var err error
	if channel.SourceMode == domain.SourcesCatalog {
		labels, err = s.stationTopics(r.Context(), body.TopicIDs)
		if err != nil {
			s.catalogError(w, err)
			return
		}
		if len(body.SourceIDs) == 0 {
			apiError(w, 400, "invalid_station", "Choose at least one available source.")
			return
		}
		if err = s.stationSources(r.Context(), channel.OwnerID, body.SourceIDs); err != nil {
			s.catalogError(w, err)
			return
		}
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		s.fail(w, err)
		return
	}
	channel.ID = "station-" + hex.EncodeToString(nonce[:12])
	channel.Labels, channel.TopicIDs, channel.SourceIDs = labels, append([]string{}, body.TopicIDs...), append([]string{}, body.SourceIDs...)
	policy := defaultPresentation()
	channel.Curation = &policy
	channel.CreatedAt, channel.UpdatedAt = s.now(), s.now()
	channel, err = s.Store.CreateChannel(r.Context(), channel)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Location", "/v1/channels/"+channel.ID)
	s.writeChannel(w, r, 201, channel)
}

func defaultPresentation() domain.CurationSettings {
	policy := domain.DefaultChannel().CurationSettings()
	policy.AllowedFormats = []string{domain.FormatExplainer, domain.FormatDiscussion, domain.FormatQuickTake}
	policy.PreferredDepth = "auto"
	policy.NarratorHostID = ""
	return policy
}

func (s *Server) updateChannel(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if !s.requirePlan(w, r, plans.CreateStations) {
		return
	}
	var body struct {
		SettingsVersion     int             `json:"settings_version"`
		Name                *string         `json:"name"`
		Description         *string         `json:"description"`
		Visibility          *string         `json:"visibility"`
		PublicationMode     *string         `json:"publication_mode"`
		PlayerStyle         json.RawMessage `json:"player_style"`
		TransitionSound     json.RawMessage `json:"transition_sound"`
		Brief               *string         `json:"brief"`
		WritingInstructions *string         `json:"writing_instructions"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	channel := producer.SnapshotChannel()
	if body.SettingsVersion < 1 || body.SettingsVersion != channel.SettingsVersion {
		apiError(w, 409, "settings_changed", "Station settings changed in another window. Reload before saving.")
		return
	}
	before := domain.JSONHash(channel)
	if body.Brief != nil {
		channel.Brief = strings.TrimSpace(*body.Brief)
	}
	if body.WritingInstructions != nil {
		channel.WritingInstructions = strings.TrimSpace(*body.WritingInstructions)
	}
	// Omission preserves the saved default; explicit null clears it.
	if len(body.PlayerStyle) > 0 && json.Unmarshal(body.PlayerStyle, &channel.PlayerStyle) != nil {
		apiError(w, 400, "invalid_station", "Choose an available player style, or null for the default.")
		return
	}
	if len(body.TransitionSound) > 0 && json.Unmarshal(body.TransitionSound, &channel.TransitionSound) != nil {
		apiError(w, 400, "invalid_station", "Choose an available transition sound, or null for the default.")
		return
	}
	if body.Name != nil {
		channel.Name = strings.TrimSpace(*body.Name)
	}
	if body.Description != nil {
		channel.Description = strings.TrimSpace(*body.Description)
	}
	if body.Visibility != nil {
		channel.Visibility = *body.Visibility
	}
	if body.PublicationMode != nil {
		if s.Auth != nil && !auth.IsOperator(r.Context()) && *body.PublicationMode != domain.PublicationManual && !(channel.AgentSessionStation() && *body.PublicationMode == domain.PublicationAutomatic) {
			apiError(w, 400, "invalid_station", "Invited creator stations use manual publication.")
			return
		}
		channel.PublicationMode = *body.PublicationMode
	}
	if err := validateStationDetails(channel); err != nil {
		apiError(w, 400, "invalid_station", err.Error())
		return
	}
	if before == domain.JSONHash(channel) {
		s.writeChannel(w, r, 200, channel)
		return
	}
	channel.UpdatedAt = s.now()
	channel, err := s.Store.SaveChannel(r.Context(), channel, body.SettingsVersion)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			apiError(w, 409, "settings_changed", "Station settings changed in another window. Reload before saving.")
		} else {
			s.fail(w, err)
		}
		return
	}
	producer.SetChannel(channel)
	s.writeChannel(w, r, 200, channel)
}

func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request) {
	if !auth.IsOperator(r.Context()) {
		apiError(w, 403, "operator_required", "Station removal requires SSH operator access.")
		return
	}
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), true)
	if !ok {
		return
	}
	if r.PathValue("id") == s.Producer.SnapshotChannel().ID {
		apiError(w, 409, "primary_station_required", "The configured primary station must remain available.")
		return
	}
	var body struct {
		SettingsVersion int `json:"settings_version"`
	}
	if !decode(w, r, &body) {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	channel := producer.SnapshotChannel()
	deleted := s.now()
	channel.DeletedAt, channel.UpdatedAt = &deleted, deleted
	channel, err := s.Store.SaveChannel(r.Context(), channel, body.SettingsVersion)
	if err != nil {
		s.catalogError(w, err)
		return
	}
	producer.SetChannel(channel)
	writeJSON(w, 200, map[string]string{"status": "deleted"})
}

func (s *Server) channelOptions(w http.ResponseWriter, r *http.Request) {
	producer, ok := s.requestChannel(w, r, r.PathValue("id"), false)
	if !ok {
		return
	}
	actor, channel := requestActor(r), producer.SnapshotChannel()
	owner := actor
	if s.channelEditable(channel, actor, r) {
		owner = channel.OwnerID
	}
	s.writeSourceOptions(w, r, owner)
}

// sourceOptions is the account's own view of sources, independent of any
// station: the shared catalog plus the listener's own feeds.
func (s *Server) sourceOptions(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.listenerActor(w, r)
	if !ok {
		return
	}
	s.writeSourceOptions(w, r, actor)
}

// accountSources lists the catalog and owner's sources visible to the actor.
func accountSources(sources []domain.Source, owner, actor string) []domain.Source {
	result := []domain.Source{}
	for _, source := range sources {
		if (source.OwnerID == "" || source.OwnerID == owner) && domain.SourceVisible(source, actor) {
			result = append(result, source)
		}
	}
	return result
}

func (s *Server) canSeeSourceFetchDetail(r *http.Request, source domain.Source) bool {
	return localAdmin(r) || s.Auth == nil || source.OwnerID != "" && source.OwnerID == requestActor(r)
}

// writeSourceOptions lists visible sources, topics, connections and add limits.
func (s *Server) writeSourceOptions(w http.ResponseWriter, r *http.Request, owner string) {
	sources, err := s.Store.Sources(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	topics, err := s.Store.Topics(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	connections, err := s.Store.Connections(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	actor := requestActor(r)
	visible, allowed := []publicSource{}, map[string]bool{}
	byID := map[string]domain.Source{}
	for _, source := range accountSources(sources, owner, actor) {
		byID[source.ID] = source
		visible = append(visible, s.sourceView(source, r))
		allowed[source.ID] = true
	}
	filtered := []domain.Connection{}
	healthConnections := []domain.Connection{}
	for _, connection := range connections {
		if allowed[connection.SourceID] {
			filtered = append(filtered, connection)
			if s.canSeeSourceFetchDetail(r, byID[connection.SourceID]) {
				healthConnections = append(healthConnections, connection)
			}
		}
	}
	runs, err := s.Store.LatestConnectionFetches(r.Context(), healthConnections)
	if err != nil {
		s.fail(w, err)
		return
	}
	// Catalog connections stay templates here. Creators receive their coarse
	// state and last success through activity, without addresses or error text;
	// only owners/operators receive detailed acquisition state in this view.
	projected := []any{}
	now := s.now()
	for _, value := range filtered {
		source := byID[value.SourceID]
		if s.canSeeSourceFetchDetail(r, source) {
			run := runs[store.ConnectionKey{SourceID: value.SourceID, TopicID: value.TopicID}]
			health := sourceConnectionHealth(source, value, run, now)
			projected = append(projected, struct {
				domain.Connection
				State string `json:"state"`
			}{value, health.State})
		} else {
			projected = append(projected, connectionTemplates([]domain.Connection{value})[0])
		}
	}
	canCreateSources, err := s.planAllowed(r, plans.CreateSources)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"sources": visible, "topics": topics, "connections": projected, "can_catalog_edit": s.Auth == nil || localAdmin(r), "can_create_sources": actor != "" && s.DynamicSources && canCreateSources, "owned_source_limit": domain.OwnedSourceLimit, "owned_source_min_interval_minutes": domain.OwnedSourceMinIntervalMinutes, "website_min_interval_minutes": domain.WebsiteMinIntervalMinutes})
}

func (s *Server) newsStatus(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("channel_id")
	if id == "" {
		id = s.Producer.SnapshotChannel().ID
	}
	producer, ok := s.requestChannel(w, r, id, false)
	if !ok {
		return
	}
	status := s.NewsStatus()
	if s.DynamicSources {
		var err error
		status, err = s.scopedNewsStatus(r, producer.SnapshotChannel(), status)
		if err != nil {
			s.fail(w, err)
			return
		}
	}
	writeJSON(w, 200, s.listenerNewsStatus(r, status))
}

func (s *Server) listenerNewsStatus(r *http.Request, status NewsStatus) NewsStatus {
	if temporaryProductionBlock(status.ProductionBlock) {
		status.ProductionBlock, status.ProductionError = "", ""
	}
	station := r.URL.Query().Get("channel_id")
	if station == "" {
		station = s.Producer.SnapshotChannel().ID
	}
	if err := s.stationProductionCapability(r.Context(), station); err != nil {
		if blocked, ok := usage.Blocked(err); ok {
			status.ProductionBlock, status.ProductionError = blocked.Code, blocked.Message
		}
	} else if s.Production != nil && s.hasGeneratedProviders() {
		_, err := s.productionAdmissionState(r.Context(), station)
		if blocked, ok := usage.Blocked(err); ok {
			status.ProductionBlock, status.ProductionError = blocked.Code, blocked.Message
		}
	}
	if s.Auth == nil || localAdmin(r) {
		return status
	}
	for i := range status.FeedErrors {
		status.FeedErrors[i].URL = ""
		status.FeedErrors[i].Error = "Source currently unavailable"
	}
	if status.ProductionError != "" && status.ProductionBlock == "" {
		status.ProductionError = "Station preparation temporarily failed."
	}
	return status
}

func (s *Server) stationPublishers(ctx context.Context, channel domain.Channel) (map[string]string, error) {
	if !s.DynamicSources {
		return s.curationPublishers(ctx)
	}
	sources, err := s.Store.Sources(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]string{}
	for _, source := range sources {
		if !domain.SourceUsable(source, channel.OwnerID) {
			continue
		}
		if channel.SourceIDs == nil {
			known[strings.ToLower(strings.TrimSpace(source.Name))] = source.Name
		}
		for _, id := range channel.SourceIDs {
			if source.ID == id && source.Enabled {
				known[strings.ToLower(strings.TrimSpace(source.Name))] = source.Name
			}
		}
	}
	return known, nil
}

func (s *Server) segmentChannel(w http.ResponseWriter, r *http.Request, segment domain.Segment) (string, bool) {
	id := s.segmentStationID(r.Context(), segment)
	if s.Auth != nil {
		actor, ok := s.listenerActor(w, r)
		if !ok {
			return "", false
		}
		actor = requestActor(r)
		var err error
		id, err = s.visiblePublicationStation(r.Context(), segment, actor, localAdmin(r))
		if err != nil {
			s.fail(w, err)
			return "", false
		}
	}
	if id == "" {
		apiError(w, 404, "not_found", "This recording has no verified station association.")
		return "", false
	}
	if (segment.PublicationID != "" || segment.Origin == domain.OriginFrame) && !s.requireStationSegment(w, r, id, segment.ID) {
		return "", false
	}
	_, ok := s.requestChannel(w, r, id, false)
	return id, ok
}

func (s *Server) segmentStationID(ctx context.Context, segment domain.Segment) string {
	id := segment.ChannelID
	if id == "" && s.Auth == nil {
		id, _ = s.Store.SegmentChannel(ctx, segment.ID)
	}
	if id == "" {
		id = s.Producer.SnapshotChannel().ID
	}
	return id
}

func (s *Server) visibleSegment(ctx context.Context, segment domain.Segment, actor string, admin bool) (bool, error) {
	if segment.PublicationID != "" || segment.Origin == domain.OriginFrame {
		return s.canReadStationSegment(ctx, segment.ChannelID, segment.ID, actor, admin)
	}
	if s.Auth != nil {
		station, err := s.visiblePublicationStation(ctx, segment, actor, admin)
		return station != "", err
	}
	channel, err := s.Store.Channel(ctx, s.segmentStationID(ctx, segment))
	if err != nil {
		return false, err
	}
	return s.channelVisible(channel, actor), nil
}

func (s *Server) visiblePublicationStation(ctx context.Context, segment domain.Segment, actor string, admin bool) (string, error) {
	stations, err := s.Store.PublishedSegmentStations(ctx, segment.ID)
	if err != nil {
		return "", err
	}
	for _, id := range stations {
		channel, err := s.Store.Channel(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", err
		}
		if s.channelVisible(channel, actor) {
			allowed, err := s.canReadStationSegment(ctx, id, segment.ID, actor, admin)
			if err != nil {
				return "", err
			}
			if !allowed {
				continue
			}
			return id, nil
		}
	}
	return "", nil
}
