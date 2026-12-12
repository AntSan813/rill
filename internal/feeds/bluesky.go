package feeds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/acquisitionurl"
	"github.com/AntSan813/rill/internal/domain"
)

const (
	BlueskyAPIBase           = "https://public.api.bsky.app" // Cached public reads require no account, key or app password.
	BlueskyFeedPageSize      = 50                            // One bounded page usually supplies the shared 20-report batch after filtering.
	BlueskyResponseLimit     = 1 << 20                       // Allow headroom over ordinary 230 KB feeds while bounding decoded memory.
	BlueskySearchLimit       = 8                             // Keep directory choices useful on small screens and limit impostor noise.
	BlueskyMinPostWords      = 3                             // Drop short reactions without a linked article.
	BlueskyTitleRunes        = 120                           // Keep text-post headlines concise while retaining the full excerpt.
	BlueskyCardTitleRunes    = 300                           // Bound external-card headings below report title validation.
	BlueskyDescriptionRunes  = 300                           // Keep directory account descriptions concise.
	BlueskyQueryRunes        = 100                           // Bound free-text directory queries; valid account identities use protocol limits.
	BlueskyRateLimitPause    = 5 * time.Minute               // Back off across all sources when the AppView omits a reset header.
	BlueskyRateLimitMaxPause = time.Hour                     // A broken or hostile reset header cannot suspend reads indefinitely.
)

var (
	ErrBlueskyAccountNotFound    = errors.New("account_not_found")
	ErrBlueskyAccountUnavailable = errors.New("account_unavailable")
	ErrBlueskyRateLimited        = errors.New("rate_limited")
	ErrBlueskyInvalidResponse    = errors.New("invalid_response")
	ErrBlueskyInvalidQuery       = errors.New("invalid_query")
)

// BlueskyActor recognizes account identities without doing any network I/O.
// Other input is directory-search text, including malformed account addresses.
func BlueskyActor(input string) (actor string, explicit bool) {
	input = strings.TrimSpace(input)
	actor = strings.TrimPrefix(input, "@")
	if domain.ValidBlueskyDID(actor) || domain.ValidBlueskyHandle(actor) {
		return actor, true
	}
	if parsed, err := url.Parse(input); err == nil && parsed.Scheme == "https" && parsed.Host == "bsky.app" && parsed.User == nil {
		parts := strings.Split(strings.TrimPrefix(parsed.Path, "/"), "/")
		if len(parts) >= 2 && parts[0] == "profile" && (domain.ValidBlueskyDID(parts[1]) || domain.ValidBlueskyHandle(parts[1])) {
			return parts[1], true
		}
	}
	return input, false
}

func ValidateBlueskyQuery(input string) error {
	input = strings.TrimSpace(input)
	if input == "" || !utf8.ValidString(input) {
		return ErrBlueskyInvalidQuery
	}
	if _, explicit := BlueskyActor(input); !explicit && utf8.RuneCountInString(input) > BlueskyQueryRunes {
		return ErrBlueskyInvalidQuery
	}
	return nil
}

type blueskyLabel struct {
	Value string `json:"val"`
}

type blueskyActorData struct {
	DID          string         `json:"did"`
	Handle       string         `json:"handle"`
	DisplayName  string         `json:"displayName"`
	Description  string         `json:"description"`
	Labels       []blueskyLabel `json:"labels"`
	Verification struct {
		VerifiedStatus string `json:"verifiedStatus"`
	} `json:"verification"`
}

func blueskyOptedOut(author blueskyActorData) bool {
	for _, label := range author.Labels {
		if label.Value == "!no-unauthenticated" {
			return true
		}
	}
	return false
}

// BlueskyProfileData contains directory facts only; adapters decide how to
// project them into source configuration and search result presentation.
type BlueskyProfileData struct {
	DID, Handle, DisplayName, Description string
	Verified, Bot                         bool
}

func blueskyProfile(data blueskyActorData) (BlueskyProfileData, error) {
	if !domain.ValidBlueskyDID(data.DID) || !domain.ValidBlueskyHandle(data.Handle) {
		return BlueskyProfileData{}, ErrBlueskyInvalidResponse
	}
	profile := BlueskyProfileData{DID: data.DID, Handle: data.Handle, DisplayName: data.DisplayName, Description: data.Description, Verified: data.Verification.VerifiedStatus == "valid"}
	for _, label := range data.Labels {
		if label.Value != "bot" {
			return BlueskyProfileData{}, ErrBlueskyAccountUnavailable
		}
		profile.Bot = true
	}
	return profile, nil
}

func BlueskyProfile(body []byte) (BlueskyProfileData, error) {
	var data blueskyActorData
	if len(body) > BlueskyResponseLimit {
		return BlueskyProfileData{}, ErrTooLarge
	}
	if err := json.Unmarshal(body, &data); err != nil {
		return BlueskyProfileData{}, ErrBlueskyInvalidResponse
	}
	return blueskyProfile(data)
}

func BlueskyCandidates(body []byte) ([]BlueskyProfileData, error) {
	var data struct {
		Actors *[]blueskyActorData `json:"actors"`
	}
	if len(body) > BlueskyResponseLimit {
		return nil, ErrTooLarge
	}
	if err := json.Unmarshal(body, &data); err != nil || data.Actors == nil {
		return nil, ErrBlueskyInvalidResponse
	}
	result := make([]BlueskyProfileData, 0, min(len(*data.Actors), BlueskySearchLimit))
	for _, actor := range *data.Actors {
		if profile, err := blueskyProfile(actor); err == nil {
			result = append(result, profile)
			if len(result) == BlueskySearchLimit {
				break
			}
		}
	}
	return result, nil
}

type blueskyFacet struct {
	Index struct {
		Start int `json:"byteStart"`
		End   int `json:"byteEnd"`
	} `json:"index"`
	Features []struct {
		Type string `json:"$type"`
		URI  string `json:"uri"`
	} `json:"features"`
}

type blueskyRecord struct {
	Text      string          `json:"text"`
	CreatedAt string          `json:"createdAt"`
	Facets    []blueskyFacet  `json:"facets"`
	Reply     json.RawMessage `json:"reply"`
}

type blueskyExternal struct {
	URI         string `json:"uri"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type blueskyEmbed struct {
	Type     string           `json:"$type"`
	External *blueskyExternal `json:"external"`
	Record   json.RawMessage  `json:"record"`
	Media    *blueskyEmbed    `json:"media"`
}

type blueskyQuote struct {
	Type   string           `json:"$type"`
	Author blueskyActorData `json:"author"`
	Labels []blueskyLabel   `json:"labels"`
	Value  blueskyRecord    `json:"value"`
	Embeds []blueskyEmbed   `json:"embeds"`
}

type blueskyFeedPost struct {
	Reason json.RawMessage `json:"reason"`
	Post   struct {
		URI       string           `json:"uri"`
		Author    blueskyActorData `json:"author"`
		Record    blueskyRecord    `json:"record"`
		Embed     blueskyEmbed     `json:"embed"`
		IndexedAt string           `json:"indexedAt"`
		Labels    []blueskyLabel   `json:"labels"`
	} `json:"post"`
}

func presentJSON(value json.RawMessage) bool {
	return len(value) > 0 && string(value) != "null"
}

func isLinkFacet(facet blueskyFacet) bool {
	for _, feature := range facet.Features {
		if feature.Type == "app.bsky.richtext.facet#link" {
			return true
		}
	}
	return false
}

// postText removes only well-formed, non-overlapping link spans. Facet offsets
// are bytes, not rune indexes; malformed offsets must never cut UTF-8 text.
func postText(record blueskyRecord) string {
	type span struct{ start, end int }
	spans := []span{}
	for _, facet := range record.Facets {
		start, end := facet.Index.Start, facet.Index.End
		if !isLinkFacet(facet) || start < 0 || end <= start || end > len(record.Text) || (start < len(record.Text) && !utf8.RuneStart(record.Text[start])) || (end < len(record.Text) && !utf8.RuneStart(record.Text[end])) {
			continue
		}
		spans = append(spans, span{start, end})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var result strings.Builder
	previous := 0
	for i := 0; i < len(spans); {
		span := spans[i]
		next, end := i+1, span.end
		for next < len(spans) && spans[next].start < end {
			end = max(end, spans[next].end)
			next++
		}
		if next != i+1 {
			i = next
			continue
		}
		result.WriteString(record.Text[previous:span.start])
		result.WriteByte(' ')
		previous = span.end
		i = next
	}
	result.WriteString(record.Text[previous:])
	return Clean(result.String())
}

func quotedRecord(embed blueskyEmbed) (quote *blueskyQuote, present bool) {
	var record json.RawMessage
	switch embed.Type {
	case "app.bsky.embed.record#view":
		record = embed.Record
	case "app.bsky.embed.recordWithMedia#view":
		var nested struct {
			Record json.RawMessage `json:"record"`
		}
		if json.Unmarshal(embed.Record, &nested) == nil {
			record = nested.Record
		}
	default:
		return nil, false
	}
	var parsed blueskyQuote
	if json.Unmarshal(record, &parsed) != nil || parsed.Type != "app.bsky.embed.record#viewRecord" || !domain.ValidBlueskyHandle(parsed.Author.Handle) || blueskyOptedOut(parsed.Author) || len(parsed.Labels) != 0 {
		return nil, true
	}
	return &parsed, true
}

func validBlueskyLink(raw string) string {
	if acquisitionurl.Validate(raw) != nil {
		return ""
	}
	canonical, err := domain.CanonicalURL(raw)
	if err != nil {
		return ""
	}
	parsed, _ := url.Parse(canonical)
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "bsky.app" || strings.HasSuffix(host, ".bsky.app") {
		return ""
	}
	return canonical
}

func externalLink(embed blueskyEmbed) (uri, title, description string) {
	if embed.Type == "app.bsky.embed.recordWithMedia#view" && embed.Media != nil {
		embed = *embed.Media
	}
	if embed.Type == "app.bsky.embed.external#view" && embed.External != nil {
		if uri = validBlueskyLink(embed.External.URI); uri != "" {
			return uri, clean(embed.External.Title, BlueskyCardTitleRunes), Clean(embed.External.Description)
		}
	}
	return "", "", ""
}

func facetLink(record blueskyRecord) string {
	for _, facet := range record.Facets {
		for _, feature := range facet.Features {
			if feature.Type == "app.bsky.richtext.facet#link" {
				if uri := validBlueskyLink(feature.URI); uri != "" {
					return uri
				}
			}
		}
	}
	return ""
}

func postLink(record blueskyRecord, embed blueskyEmbed) (uri, cardTitle, cardDescription string) {
	if uri, title, description := externalLink(embed); uri != "" {
		return uri, title, description
	}
	if uri := facetLink(record); uri != "" {
		return uri, "", ""
	}
	if quote, _ := quotedRecord(embed); quote != nil {
		for _, quotedEmbed := range quote.Embeds {
			if uri, title, description := externalLink(quotedEmbed); uri != "" {
				return uri, title, description
			}
		}
		if uri := facetLink(quote.Value); uri != "" {
			return uri, "", ""
		}
	}
	return "", "", ""
}

func headline(text string) string {
	text = Clean(text)
	runes := []rune(text)
	for i, value := range runes {
		if (value == '.' || value == '!' || value == '?') && (i+1 == len(runes) || unicode.IsSpace(runes[i+1])) {
			runes = runes[:i+1]
			break
		}
	}
	if len(runes) <= BlueskyTitleRunes {
		return string(runes)
	}
	cut := BlueskyTitleRunes
	for i := cut; i > 0; i-- {
		if unicode.IsSpace(runes[i]) {
			cut = i
			break
		}
	}
	return strings.TrimSpace(string(runes[:cut])) + "…"
}

func blueskyReport(item blueskyFeedPost, source domain.Source, did string, now time.Time) (domain.Article, bool) {
	post := item.Post
	if presentJSON(post.Record.Reply) || len(post.Labels) != 0 {
		return domain.Article{}, false
	}
	quote, hasQuote := quotedRecord(post.Embed)
	if hasQuote && quote == nil {
		return domain.Article{}, false
	}
	text, quotedText := postText(post.Record), ""
	if quote != nil {
		quotedText = postText(quote.Value)
	}
	linked, cardTitle, cardDescription := postLink(post.Record, post.Embed)
	if linked == "" && len(strings.Fields(text+" "+quotedText)) < BlueskyMinPostWords {
		return domain.Article{}, false
	}
	parts := strings.Split(strings.TrimPrefix(post.URI, "at://"), "/")
	if !strings.HasPrefix(post.URI, "at://") || len(parts) != 3 || parts[0] != did || parts[1] != "app.bsky.feed.post" {
		return domain.Article{}, false
	}
	permalink := domain.BlueskyPostURL(did, parts[2])
	if permalink == "" {
		return domain.Article{}, false
	}
	created, err := time.Parse(time.RFC3339Nano, post.Record.CreatedAt)
	if err != nil {
		return domain.Article{}, false
	}
	indexed, err := time.Parse(time.RFC3339Nano, post.IndexedAt)
	if err != nil {
		return domain.Article{}, false
	}
	if indexed.Before(created) {
		created = indexed
	}
	title := cardTitle
	if title == "" {
		if text != "" {
			title = headline(text)
		} else {
			title = headline(quotedText)
		}
	}
	if title == "" && linked != "" {
		parsed, _ := url.Parse(linked) // postLink already validated the address.
		path := strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(parsed.Path)
		title = clean(strings.TrimPrefix(parsed.Hostname(), "www.")+" "+path, BlueskyTitleRunes)
	}
	sections := []string{}
	if text != "" {
		sections = append(sections, text)
	}
	if quote != nil && quotedText != "" {
		sections = append(sections, "Quoting @"+quote.Author.Handle+": "+quotedText)
	}
	if linked != "" {
		parsed, _ := url.Parse(linked)
		linkText := "Linked article (" + strings.TrimPrefix(parsed.Hostname(), "www.") + ")"
		if cardTitle != "" || cardDescription != "" {
			details := cardTitle
			if details != "" && !strings.HasSuffix(details, ".") && !strings.HasSuffix(details, "!") && !strings.HasSuffix(details, "?") {
				details += "."
			}
			details = strings.TrimSpace(details + " " + cardDescription)
			linkText += ": " + details
		}
		sections = append(sections, linkText)
	}
	report, err := domain.NormalizeArticle(domain.Article{Type: "post", URL: permalink, LinkedURL: linked, Publisher: source.PublisherName(), AcquisitionScope: source.OwnerID, Title: title, Excerpt: strings.Join(sections, "\n\n"), PublishedAt: created}, now)
	return report, err == nil
}

func BlueskyReports(body []byte, source domain.Source, now time.Time, limit int) (FetchResult, error) {
	did, valid := domain.BlueskyDID(source.URL)
	if !valid {
		return FetchResult{}, errors.New("invalid_configuration")
	}
	var data struct {
		Feed *[]blueskyFeedPost `json:"feed"`
	}
	if len(body) > BlueskyResponseLimit {
		return FetchResult{}, ErrTooLarge
	}
	if err := json.Unmarshal(body, &data); err != nil || data.Feed == nil {
		return FetchResult{}, ErrBlueskyInvalidResponse
	}
	reports := make([]domain.Article, 0, len(*data.Feed))
	for _, item := range *data.Feed {
		if presentJSON(item.Reason) || item.Post.Author.DID != did {
			continue
		}
		if blueskyOptedOut(item.Post.Author) {
			return FetchResult{}, ErrBlueskyAccountUnavailable
		}
		if report, valid := blueskyReport(item, source, did, now); valid {
			reports = append(reports, report)
		}
	}
	sort.SliceStable(reports, func(i, j int) bool { return reports[i].PublishedAt.After(reports[j].PublishedAt) })
	if limit <= 0 {
		limit = DefaultMaxItems
	}
	if len(reports) > limit {
		reports = reports[:limit]
	}
	return FetchResult{Reports: reports}, nil
}

func BlueskyError(status int, body []byte) error {
	var response struct{ Error, Message string }
	if err := json.Unmarshal(body, &response); err != nil {
		return ErrBlueskyInvalidResponse
	}
	if response.Error == "AccountTakedown" || response.Error == "AccountDeactivated" {
		return ErrBlueskyAccountUnavailable
	}
	if status == http.StatusBadRequest && strings.Contains(strings.ToLower(response.Message), "profile not found") {
		return ErrBlueskyAccountNotFound
	}
	if status == http.StatusTooManyRequests {
		return ErrBlueskyRateLimited
	}
	return fmt.Errorf("http_%d", status)
}

var blueskyPauseMu sync.Mutex
var blueskyPausedUntil time.Time

func blueskyPauseUntil(headers http.Header, now time.Time) time.Time {
	until := now.Add(BlueskyRateLimitPause)
	provided := false
	if value := strings.TrimSpace(headers.Get("Retry-After")); value != "" {
		if seconds, err := strconv.ParseUint(value, 10, 64); err == nil || errors.Is(err, strconv.ErrRange) {
			// Clamp before multiplying, so even enormous headers cannot overflow Duration.
			until = now.Add(time.Duration(min(seconds, uint64(BlueskyRateLimitMaxPause/time.Second))) * time.Second)
			provided = true
		} else if date, err := http.ParseTime(value); err == nil {
			until = date
			provided = true
		}
	}
	if !provided {
		value := strings.TrimSpace(headers.Get("ratelimit-reset"))
		if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
			// Clamp Unix seconds before constructing Time: extreme signed values
			// can overflow Time's internal representation and appear in the past.
			switch {
			case seconds <= now.Unix():
				until = now
			case seconds >= now.Add(BlueskyRateLimitMaxPause).Unix():
				until = now.Add(BlueskyRateLimitMaxPause)
			default:
				until = time.Unix(seconds, 0)
			}
		} else if errors.Is(err, strconv.ErrRange) && !strings.HasPrefix(value, "-") {
			until = now.Add(BlueskyRateLimitMaxPause)
		}
	}
	if until.After(now.Add(BlueskyRateLimitMaxPause)) {
		until = now.Add(BlueskyRateLimitMaxPause)
	}
	if until.Before(now) {
		until = now
	}
	return until
}

func (c Client) blueskyGET(ctx context.Context, method string, params url.Values) ([]byte, error) {
	now := c.evidenceNow()
	blueskyPauseMu.Lock()
	paused := now.Before(blueskyPausedUntil)
	blueskyPauseMu.Unlock()
	if paused {
		return nil, ErrBlueskyRateLimited
	}
	base := c.BlueskyAPI
	if base == "" {
		base = BlueskyAPIBase
	}
	document, err := c.fetchDocument(ctx, strings.TrimSuffix(base, "/")+"/xrpc/"+method+"?"+params.Encode(), documentOptions{
		accept: "application/json", bodyLimit: BlueskyResponseLimit, allowStatus: true,
		checkRedirect: func(*http.Request, []*http.Request) error { return ErrBlockedRedirect },
	})
	if err != nil {
		return nil, err
	}
	if document.StatusCode == http.StatusTooManyRequests {
		until := blueskyPauseUntil(document.Headers, c.evidenceNow())
		blueskyPauseMu.Lock()
		if until.After(blueskyPausedUntil) {
			blueskyPausedUntil = until
		}
		blueskyPauseMu.Unlock()
	}
	if document.StatusCode != http.StatusOK {
		return nil, BlueskyError(document.StatusCode, document.Body)
	}
	contentType, _, err := mime.ParseMediaType(document.ContentType)
	if err != nil || contentType != "application/json" {
		return nil, ErrBlueskyInvalidResponse
	}
	if !json.Valid(document.Body) {
		return nil, ErrBlueskyInvalidResponse
	}
	return document.Body, nil
}

func (c Client) BlueskySearch(ctx context.Context, query string) ([]byte, error) {
	if err := ValidateBlueskyQuery(query); err != nil {
		return nil, err
	}
	return c.blueskyGET(ctx, "app.bsky.actor.searchActors", url.Values{"q": {strings.TrimSpace(query)}, "limit": {strconv.Itoa(BlueskySearchLimit)}})
}

func (c Client) BlueskyProfileOf(ctx context.Context, actor string) ([]byte, error) {
	return c.blueskyGET(ctx, "app.bsky.actor.getProfile", url.Values{"actor": {actor}})
}

func (c Client) BlueskyAuthorFeed(ctx context.Context, did string) ([]byte, error) {
	return c.blueskyGET(ctx, "app.bsky.feed.getAuthorFeed", url.Values{"actor": {did}, "limit": {strconv.Itoa(BlueskyFeedPageSize)}, "filter": {"posts_no_replies"}})
}
