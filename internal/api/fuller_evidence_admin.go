package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/acquisition"
	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/feeds"
	"github.com/AntSan813/rill/internal/plans"
	"github.com/AntSan813/rill/internal/store"
)

func (s *Server) registerFullerEvidenceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/admin/settings/fuller-evidence", s.fullerEvidenceSettings)
	mux.HandleFunc("PUT /v1/admin/settings/fuller-evidence", s.updateFullerEvidenceSettings)
	mux.HandleFunc("GET /v1/admin/settings/fuller-evidence/revisions", s.fullerEvidenceSettingsRevisions)
	mux.HandleFunc("POST /v1/admin/sources/full-articles", s.enableCatalogFullArticles)
	mux.HandleFunc("POST /v1/admin/full-article-defaults", s.fullArticleDefaults)
	mux.HandleFunc("POST /v1/admin/feed-preview", s.sourcePreview)
	mux.HandleFunc("POST /v1/sources/preview", s.sourcePreview)
	mux.HandleFunc("POST /v1/admin/source-search", s.sourceSearch)
	mux.HandleFunc("POST /v1/sources/search", s.sourceSearch)
}

func fullerEvidenceAdmin(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Set("Cache-Control", "private, no-store")
	if !localAdmin(r) {
		apiError(w, http.StatusForbidden, "admin_required", "Only an administrator can inspect catalog sources and configure catalog article evidence.")
		return false
	}
	return true
}

func (s *Server) fullerEvidenceSettings(w http.ResponseWriter, r *http.Request) {
	if !fullerEvidenceAdmin(w, r) {
		return
	}
	value, err := s.Store.FullerEvidenceSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) updateFullerEvidenceSettings(w http.ResponseWriter, r *http.Request) {
	if !fullerEvidenceAdmin(w, r) {
		return
	}
	var body store.FullerEvidenceSettings
	if !decode(w, r, &body) {
		return
	}
	actor := ""
	if principal, ok := auth.FromContext(r.Context()); ok {
		actor = principal.AccountID
	}
	value, err := s.Store.SaveFullerEvidenceSettings(r.Context(), body.PermissionNote, body.Revision, actor, s.Auth == nil && localAdmin(r), s.now())
	switch {
	case errors.Is(err, store.ErrConflict):
		s.catalogError(w, err)
	case errors.Is(err, auth.ErrInvalidInput):
		apiError(w, http.StatusBadRequest, "invalid_configuration", "Use a default article permission note of 1–500 characters.")
	case errors.Is(err, auth.ErrUnauthorized), errors.Is(err, auth.ErrAccountNotFound):
		apiError(w, http.StatusForbidden, "admin_required", "An active administrator account is required to configure article evidence.")
	case err != nil:
		s.fail(w, err)
	default:
		writeJSON(w, http.StatusOK, value)
	}
}

func (s *Server) fullerEvidenceSettingsRevisions(w http.ResponseWriter, r *http.Request) {
	if !fullerEvidenceAdmin(w, r) {
		return
	}
	values, err := s.Store.FullerEvidenceSettingsRevisions(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revisions": values})
}

func articleHosts(feedURL string, links []string) []string {
	hosts := []string{}
	for _, raw := range append([]string{feedURL}, links...) {
		if err := acquisitionurl.Validate(raw); err != nil {
			continue
		}
		u, _ := url.Parse(raw)
		policy, err := domain.NormalizeFullerEvidencePolicy(domain.FullerEvidencePolicy{AllowedHosts: []string{u.Hostname()}})
		if err != nil {
			continue
		}
		host := domain.ArticleSite(policy.AllowedHosts[0])
		found := false
		for _, existing := range hosts {
			found = found || existing == host
		}
		if !found {
			hosts = append(hosts, host)
		}
		if len(hosts) == 4 {
			break
		}
	}
	return hosts
}

func (s *Server) sourceArticleHosts(ctx context.Context, source domain.Source) ([]string, error) {
	if source.Kind == "website" {
		return articleHosts(source.URL, nil), nil
	}
	links := []string{}
	if source.ID != "" {
		current, err := s.Store.Source(ctx, source.ID)
		if err != nil {
			return nil, err
		}
		savedURL, _ := domain.CanonicalURL(current.URL)
		draftURL, _ := domain.CanonicalURL(source.URL)
		// Old feed results must not authorize hosts for a replacement feed.
		if savedURL == draftURL && current.OwnerID == source.OwnerID {
			links, err = s.Store.RecentSourceCaptureURLs(ctx, source.ID, current.OwnerID)
			if err != nil {
				return nil, err
			}
		}
	}
	address := source.URL
	if source.Kind == "bluesky" {
		address = ""
	}
	return articleHosts(address, links), nil
}

func (s *Server) saveSourceConfiguration(ctx context.Context, source domain.Source) (domain.Source, error) {
	if err := acquisitionurl.Validate(source.URL); err != nil {
		return source, err
	}
	if source.FullerEvidence != nil && source.FullerEvidence.Enabled && len(source.FullerEvidence.AllowedHosts) == 0 {
		policy := *source.FullerEvidence
		var err error
		policy.AllowedHosts, err = s.sourceArticleHosts(ctx, source)
		if err != nil {
			return source, err
		}
		source.FullerEvidence = &policy
	}
	return s.Store.SaveSource(ctx, source, source.Version, s.now())
}

func (s *Server) fullArticleDefaults(w http.ResponseWriter, r *http.Request) {
	if !fullerEvidenceAdmin(w, r) {
		return
	}
	var body struct {
		URL      string `json:"url"`
		SourceID string `json:"source_id"`
	}
	if !decode(w, r, &body) {
		return
	}
	if err := acquisitionurl.Validate(body.URL); err != nil {
		s.catalogError(w, err)
		return
	}
	source := domain.Source{URL: body.URL}
	if did, ok := domain.BlueskyDID(source.URL); ok && source.URL == domain.BlueskyProfileURL(did) {
		source.Kind = "bluesky"
	}
	if body.SourceID != "" {
		current, err := s.Store.Source(r.Context(), body.SourceID)
		if err != nil || current.OwnerID != "" {
			if err == nil {
				err = store.ErrNotFound
			}
			s.fail(w, err)
			return
		}
		source.ID = current.ID
		savedURL, _ := domain.CanonicalURL(current.URL)
		draftURL, _ := domain.CanonicalURL(source.URL)
		if savedURL == draftURL {
			source.Kind = current.Kind
		}
	}
	hosts, err := s.sourceArticleHosts(r.Context(), source)
	if err != nil {
		s.fail(w, err)
		return
	}
	settings, err := s.Store.FullerEvidenceSettings(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"allowed_hosts": hosts, "permission_note": settings.PermissionNote})
}

type catalogFullArticlesResult struct {
	SourceID string         `json:"source_id"`
	Name     string         `json:"name"`
	Status   string         `json:"status"`
	Error    string         `json:"error,omitempty"`
	Source   *domain.Source `json:"source,omitempty"`
}

func (s *Server) enableCatalogFullArticles(w http.ResponseWriter, r *http.Request) {
	if !fullerEvidenceAdmin(w, r) {
		return
	}
	var body struct{}
	if !decode(w, r, &body) {
		return
	}
	sources, err := s.Store.Sources(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	results := []catalogFullArticlesResult{}
	changed := false
	for _, source := range sources {
		if source.OwnerID != "" {
			continue
		}
		result := catalogFullArticlesResult{SourceID: source.ID, Name: source.Name, Status: "unchanged"}
		if source.FullerEvidence != nil && source.FullerEvidence.Enabled {
			result.Source = &source
		} else {
			policy := domain.FullerEvidencePolicy{}
			if source.FullerEvidence != nil {
				policy = *source.FullerEvidence
			}
			policy.Enabled = true
			source.FullerEvidence = &policy
			saved, err := s.saveSourceConfiguration(r.Context(), source)
			if err != nil {
				result.Status, result.Error = "failed", err.Error()
			} else {
				result.Status, result.Source, changed = "enabled", &saved, true
			}
		}
		results = append(results, result)
	}
	if changed {
		s.wakeNews()
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

const (
	// SourcePreviewStartLimit bounds account-driven network work while allowing address corrections.
	SourcePreviewStartLimit = 20
	// SourcePreviewWindow lets occasional setup bursts expire without a persistent quota.
	SourcePreviewWindow = 10 * time.Minute
	// SourcePreviewActiveLimit prevents overlapping discovery work for the same account.
	SourcePreviewActiveLimit = 1
)

type sourcePreviewState struct {
	active int
	starts []time.Time
}

func (s *Server) beginSourcePreview(account string) (func(), bool) {
	s.previewMu.Lock()
	defer s.previewMu.Unlock()
	if s.previews == nil {
		s.previews = map[string]*sourcePreviewState{}
	}
	state := s.previews[account]
	if state == nil {
		state = &sourcePreviewState{}
		s.previews[account] = state
	}
	now := s.now()
	cutoff := now.Add(-SourcePreviewWindow)
	first := 0
	for first < len(state.starts) && !state.starts[first].After(cutoff) {
		first++
	}
	state.starts = state.starts[first:]
	if state.active >= SourcePreviewActiveLimit || len(state.starts) >= SourcePreviewStartLimit {
		return nil, false
	}
	state.active++
	state.starts = append(state.starts, now)
	return func() {
		s.previewMu.Lock()
		defer s.previewMu.Unlock()
		state.active--
	}, true
}

func sourcePreviewError(w http.ResponseWriter, err error) {
	code := err.Error()
	message := "Could not preview this public source."
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		code = "timeout"
	case code == "invalid_feed_url", code == "not_public_address", code == "timeout", code == "unreachable", code == "too_large", code == "no_usable_items", code == "blocked_redirect", code == "too_many_redirects", code == "no_items_found", code == "robots_disallowed", code == "robots_unavailable", code == "not_html", code == "redirect_not_allowed", code == "account_not_found", code == "account_unavailable", code == "rate_limited", code == "invalid_response", code == "invalid_query":
	default:
		status := 0
		if len(code) == len("http_000") && code[:5] == "http_" {
			status, _ = strconv.Atoi(code[5:])
		}
		if status < 100 || status > 599 {
			code = "feed_preview_failed"
		}
	}
	apiError(w, http.StatusBadRequest, code, message)
}

// admitSourceLookup keeps directory search and preview under one capability and
// account admission policy. The returned finish must run for every admitted call.
func (s *Server) admitSourceLookup(w http.ResponseWriter, r *http.Request) (adminRoute bool, finish func(), ok bool) {
	w.Header().Set("Cache-Control", "private, no-store")
	adminRoute = strings.HasPrefix(r.URL.Path, "/v1/admin/")
	finish = func() {}
	if adminRoute {
		if !fullerEvidenceAdmin(w, r) {
			return adminRoute, finish, false
		}
	} else {
		actor, ok := s.listenerActor(w, r)
		if !ok {
			return adminRoute, finish, false
		}
		if actor == "" && !localAdmin(r) {
			apiError(w, 400, "listener_required", "Provide a listener identity to preview a source.")
			return adminRoute, finish, false
		}
		if !s.requirePlan(w, r, plans.CreateSources) {
			return adminRoute, finish, false
		}
		if !localAdmin(r) {
			account := actor
			if principal, ok := auth.FromContext(r.Context()); ok {
				account = principal.AccountID
			}
			admittedFinish, allowed := s.beginSourcePreview(account)
			if !allowed {
				apiError(w, http.StatusTooManyRequests, "preview_limit", "Too many previews; try again in a few minutes.")
				return adminRoute, finish, false
			}
			finish = admittedFinish
		}
	}
	return adminRoute, finish, true
}

func (s *Server) sourceSearch(w http.ResponseWriter, r *http.Request) {
	_, finish, ok := s.admitSourceLookup(w, r)
	if !ok {
		return
	}
	defer finish()
	var body struct {
		Kind  string `json:"kind"`
		Query string `json:"query"`
	}
	if !decode(w, r, &body) {
		return
	}
	searcher, ok := s.sourceConnectors()[body.Kind].(acquisition.Searcher)
	if !ok {
		apiError(w, http.StatusBadRequest, "search_unsupported", "This source connector does not support account search.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), feeds.FeedRequestTimeout)
	defer cancel()
	candidates, err := searcher.Search(ctx, body.Query)
	if err != nil {
		sourcePreviewError(w, err)
		return
	}
	if candidates == nil {
		candidates = []acquisition.Candidate{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
}

func (s *Server) sourcePreview(w http.ResponseWriter, r *http.Request) {
	adminRoute, finish, ok := s.admitSourceLookup(w, r)
	if !ok {
		return
	}
	defer finish()
	var body struct {
		URL          string                `json:"url"`
		AllowedHosts []string              `json:"allowed_hosts"`
		Kind         string                `json:"kind"`
		Website      *domain.WebsiteConfig `json:"website"`
		Bluesky      *domain.BlueskyConfig `json:"bluesky"`
	}
	if !decode(w, r, &body) {
		return
	}
	// Validate before the injectable client as well as at the guarded transport.
	if err := acquisitionurl.Validate(body.URL); err != nil {
		sourcePreviewError(w, err)
		return
	}
	policy, err := domain.NormalizeFullerEvidencePolicy(domain.FullerEvidencePolicy{AllowedHosts: body.AllowedHosts})
	if err != nil {
		s.catalogError(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), feeds.FeedRequestTimeout)
	defer cancel()
	var discovery acquisition.Discovery
	if body.Kind == "" {
		if body.Website != nil || body.Bluesky != nil {
			s.catalogError(w, errors.New("choose the source kind before setting connector options"))
			return
		}
		discovery, err = acquisition.Discover(ctx, s.FeedClient, body.URL, s.now())
	} else {
		draft := domain.Source{Name: "Source preview", Kind: body.Kind, URL: body.URL, Access: "public", Website: body.Website, Bluesky: body.Bluesky}
		if err := draft.Validate(); err != nil {
			s.catalogError(w, err)
			return
		}
		connector, ok := s.sourceConnectors()[body.Kind]
		if !ok {
			apiError(w, 400, "invalid_configuration", "This source connector is not installed.")
			return
		}
		// Built-in inspections share the connector's preview implementation and
		// retain final addresses, source names and detected Website patterns.
		if inspector, ok := connector.(acquisition.Inspector); ok {
			draft.Name = ""
			discovery, err = inspector.Inspect(ctx, draft, s.now())
		} else {
			discovery.Source = draft
			discovery.Items, err = connector.Preview(ctx, draft, s.now())
		}
	}
	if err != nil {
		sourcePreviewError(w, err)
		return
	}
	items := discovery.Items
	if len(items) > feeds.PreviewItemLimit {
		items = items[:feeds.PreviewItemLimit]
	}
	if len(policy.AllowedHosts) == 0 {
		links := make([]string, 0, len(items))
		address := discovery.Source.URL
		if discovery.Source.Kind == "bluesky" {
			address = ""
		}
		if discovery.Source.Kind != "website" {
			for _, item := range items {
				if discovery.Source.Kind == "bluesky" {
					links = append(links, item.LinkedURL)
				} else {
					links = append(links, item.URL)
				}
			}
		}
		policy.AllowedHosts = articleHosts(address, links)
	}
	type previewItem struct {
		feeds.PreviewItem
		ArticleHostAllowed bool `json:"article_host_allowed"`
	}
	values := make([]previewItem, 0, len(items))
	for _, item := range items {
		allowed := false
		address := item.URL
		if item.LinkedURL != "" || discovery.Source.Kind == "bluesky" {
			address = item.LinkedURL
		}
		if err := acquisitionurl.Validate(address); err == nil {
			u, _ := url.Parse(address)
			allowed = domain.ArticleHostAllowed(u.Hostname(), policy.AllowedHosts)
		}
		values = append(values, previewItem{PreviewItem: item, ArticleHostAllowed: allowed})
	}
	alternatives := discovery.Alternatives
	if alternatives == nil {
		alternatives = []acquisition.Alternative{}
	}
	response := map[string]any{"kind": discovery.Source.Kind, "url": discovery.Source.URL, "name": discovery.Source.Name, "items": values, "alternatives": alternatives}
	if discovery.Source.Website != nil {
		response["website"] = discovery.Source.Website
	}
	if discovery.Source.Bluesky != nil {
		response["bluesky"] = discovery.Source.Bluesky
	}
	if adminRoute || localAdmin(r) {
		response["allowed_hosts"] = policy.AllowedHosts
	}
	writeJSON(w, http.StatusOK, response)
}
