package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ArticleURLLimit bounds persisted report and linked article addresses in bytes.
const ArticleURLLimit = 2000

type Article struct {
	AcquisitionScope string          `json:"acquisition_scope,omitempty"`
	ID               string          `json:"id"`
	URL              string          `json:"url"`
	Publisher        string          `json:"publisher"`
	Title            string          `json:"title"`
	Excerpt          string          `json:"excerpt"`
	PublishedAt      time.Time       `json:"published_at"`
	RetrievedAt      time.Time       `json:"retrieved_at"`
	Labels           []string        `json:"labels"`
	FullerEvidence   *FullerEvidence `json:"fuller_evidence,omitempty"`
	Type             string          `json:"type,omitempty"`
	LinkedURL        string          `json:"linked_url,omitempty"`
}

// CaptureURL is the article page authorized for Full article acquisition.
// A text-only post has no article to capture.
func (article Article) CaptureURL() string {
	if article.Type == "post" {
		return article.LinkedURL
	}
	return article.URL
}

type Story struct {
	AcquisitionScope   string      `json:"acquisition_scope,omitempty"`
	Origin             string      `json:"origin,omitempty"`
	ChannelID          string      `json:"channel_id,omitempty"`
	References         []Reference `json:"references,omitempty"`
	ID                 string      `json:"id"`
	Title              string      `json:"title"`
	Summary            string      `json:"summary"`
	Labels             []string    `json:"labels"`
	Sources            []Article   `json:"sources"`
	Version            int         `json:"version"`
	DevelopmentVersion int         `json:"development_version,omitempty"`
	ChangeKind         string      `json:"change_kind,omitempty"`
	ChangeReason       string      `json:"change_reason,omitempty"`
	TopicIDs           []string    `json:"topic_ids,omitempty"`
	FirstSeen          time.Time   `json:"first_seen"`
	UpdatedAt          time.Time   `json:"updated_at"`
	LatestPublishedAt  time.Time   `json:"latest_published_at"`
	Importance         float64     `json:"importance"`
	Breaking           bool        `json:"breaking"`
	EditorialOverride  bool        `json:"editorial_override,omitempty"`
	MergedIntoStoryID  string      `json:"merged_into_story_id,omitempty"`
}

type Host struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Role        string `json:"role"`
	Personality string `json:"personality"`
	Voice       string `json:"voice"`
	Delivery    string `json:"delivery,omitempty"`
}

type Channel struct {
	PublicationMode string  `json:"publication_mode,omitempty"`
	SourceMode      string  `json:"source_mode,omitempty"`
	SettingsVersion int     `json:"settings_version,omitempty"`
	PlayerStyle     *string `json:"player_style,omitempty"`
	TransitionSound *string `json:"transition_sound,omitempty"`
	// Deprecated: legacy guidance is used only when no producer brief revision exists.
	Brief string `json:"brief,omitempty"`
	// Deprecated: legacy guidance is used only when no producer brief revision exists.
	WritingInstructions string `json:"writing_instructions,omitempty"`
	// Read projections from station_brief_revisions; never part of channel JSON.
	ProducerBrief         *ProducerBrief `json:"-"`
	ProducerBriefRevision int            `json:"-"`
	ID                    string         `json:"id"`
	OwnerID               string         `json:"owner_id,omitempty"`
	Visibility            string         `json:"visibility,omitempty"`
	Name                  string         `json:"name"`
	Description           string         `json:"description"`
	Labels                []string       `json:"labels"`
	TopicIDs              []string       `json:"topic_ids,omitempty"`
	// nil selects eligible catalog and owner sources; an empty selection allows none.
	SourceIDs []string          `json:"source_ids"`
	Hosts     []Host            `json:"hosts"`
	Curation  *CurationSettings `json:"curation,omitempty"`
	CreatedAt time.Time         `json:"created_at,omitzero"`
	UpdatedAt time.Time         `json:"updated_at,omitzero"`
	DeletedAt *time.Time        `json:"deleted_at,omitempty"`
}

type CurationSettings struct {
	StoriesPerShow int `json:"stories_per_show"`
	MaxAgeHours    int `json:"max_age_hours"`
	// Deprecated: retained for stored settings and rollback; writing follows the reporting.
	MaxSegmentSeconds int `json:"max_segment_seconds,omitempty"`
	// Deprecated: retained for stored settings and rollback; long-form follows depth and evidence.
	LongFormSeconds int                `json:"long_form_seconds,omitempty"`
	Diversity       string             `json:"diversity"`
	Sources         []SourcePreference `json:"sources,omitempty"`
	AllowedFormats  []string           `json:"allowed_formats,omitempty"`
	PreferredDepth  string             `json:"preferred_depth,omitempty"`
	NarratorHostID  string             `json:"narrator_host_id,omitempty"`
}

type SourcePreference struct {
	Publisher string  `json:"publisher"`
	Weight    float64 `json:"weight"`
}

func (policy CurationSettings) Valid() bool {
	if !policy.ValidPresentation() {
		return false
	}
	if policy.StoriesPerShow < 1 || policy.StoriesPerShow > 15 || policy.MaxAgeHours < 1 || policy.MaxAgeHours > 14*24 || (policy.Diversity != "balanced" && policy.Diversity != "priority") || len(policy.Sources) > 32 {
		return false
	}
	if policy.MaxSegmentSeconds != 0 && (policy.MaxSegmentSeconds < 60 || policy.MaxSegmentSeconds > 600) {
		return false
	}
	if policy.LongFormSeconds != 0 && (policy.LongFormSeconds < 60 || policy.LongFormSeconds > 900) {
		return false
	}
	seen := map[string]bool{}
	for _, source := range policy.Sources {
		name := strings.ToLower(strings.TrimSpace(source.Publisher))
		if name == "" || len(source.Publisher) > 120 || seen[name] || (source.Weight != 0.5 && source.Weight != 1 && source.Weight != 1.5) {
			return false
		}
		seen[name] = true
	}
	return true
}

func (channel Channel) CurationSettings() CurationSettings {
	if channel.Curation != nil {
		policy := *channel.Curation
		policy.Sources = append([]SourcePreference(nil), policy.Sources...)
		if policy.MaxSegmentSeconds == 0 {
			policy.MaxSegmentSeconds = 180
		}
		if policy.LongFormSeconds == 0 {
			policy.LongFormSeconds = 420
		}
		return policy.NormalizedPresentation()
	}
	return (CurationSettings{StoriesPerShow: 5, MaxAgeHours: 14 * 24, MaxSegmentSeconds: 180, LongFormSeconds: 420, Diversity: "balanced"}).NormalizedPresentation()
}

func DefaultChannel() Channel {
	return Channel{ID: "ai-tech", Name: "The AI Signal", Description: "AI and technology, explained in conversation.", Labels: []string{"AI", "Technology", "Models", "Research", "Products", "Policy", "Business", "Infrastructure"}, Hosts: []Host{
		{ID: "mara", Name: "Mara", Role: "anchor", Personality: "Warm, clear and perceptive. Make the story easy to follow, explain what the reporting actually supports, and invite Jules into the conversation. Sound like a well-informed friend, with concise observations and room for uncertainty.", Voice: "marin", Delivery: "Warm, grounded and conversational. Varied phrasing and natural pauses; an inviting radio anchor rather than a formal announcer."},
		{ID: "jules", Name: "Jules", Role: "co-host", Personality: "Curious, technically literate and lightly witty. Ask the question a busy listener would ask, find the practical implication, and react to Mara's actual point. Use occasional dry humor when it fits, while keeping speculation clear and avoiding manufactured disagreement.", Voice: "cedar", Delivery: "Curious and upbeat, with a slightly quicker conversational pace. Expressive questions, small thoughtful pauses and occasional dry amusement, without exaggerated enthusiasm."},
	}}
}

type Turn struct {
	HostID    string   `json:"host_id"`
	Text      string   `json:"text"`
	Kind      string   `json:"kind"`
	SourceIDs []string `json:"source_ids"`
}

type Memory struct {
	AcquisitionScope string    `json:"acquisition_scope,omitempty"`
	StoryID          string    `json:"story_id"`
	Title            string    `json:"title"`
	Summary          string    `json:"summary"`
	AsOf             time.Time `json:"as_of"`
	Sources          []Article `json:"sources"`
	Reason           string    `json:"reason"`
}

type Segment struct {
	FormatReason              string                  `json:"format_reason,omitempty"`
	FormatShortlist           []string                `json:"format_shortlist,omitempty"`
	Length                    *SegmentLength          `json:"length,omitempty"`
	Format                    string                  `json:"format,omitempty"`
	PublicationID             string                  `json:"publication_id,omitempty"`
	Origin                    string                  `json:"origin,omitempty"`
	Context                   string                  `json:"context,omitempty"`
	References                []Reference             `json:"references,omitempty"`
	StoryReferences           []StoryDocumentSnapshot `json:"story_references,omitempty"`
	AuthorKind                string                  `json:"author_kind,omitempty"`
	AuthorHandle              string                  `json:"author_handle,omitempty"`
	ScriptRevision            int                     `json:"script_revision,omitempty"`
	ChannelID                 string                  `json:"channel_id,omitempty"`
	Hosts                     []Host                  `json:"hosts"`
	ID                        string                  `json:"id"`
	CacheKey                  string                  `json:"-"`
	DialogueConfigFingerprint string                  `json:"dialogue_config_fingerprint,omitempty"`
	WritingEvidenceVersion    string                  `json:"writing_evidence_version,omitempty"`
	StoryID                   string                  `json:"story_id"`
	StoryVersion              int                     `json:"story_version"`
	DevelopmentVersion        int                     `json:"development_version,omitempty"`
	EvidenceFingerprint       string                  `json:"evidence_fingerprint,omitempty"`
	ReportIDs                 []string                `json:"report_ids,omitempty"`
	Title                     string                  `json:"title"`
	Mode                      string                  `json:"mode"`
	Turns                     []Turn                  `json:"turns"`
	Sources                   []Article               `json:"sources"`
	ReportingSources          *[]Article              `json:"reporting_sources,omitempty"` // Nil preserves stored JSON identities; API reads include empty projections.
	Memories                  []Memory                `json:"memories"`
	CreatedAt                 time.Time               `json:"created_at"`
	EstimatedSeconds          int                     `json:"estimated_seconds"`
	Writer                    string                  `json:"writer"`
	Review                    string                  `json:"review"`
	SourceReview              string                  `json:"source_review,omitempty"`
}

// SegmentLength retains the writing inputs with the immutable conversation.
// A nil record preserves historical segment JSON without inventing a reason.
type SegmentLength struct {
	Depth         string `json:"depth"`
	Weight        string `json:"weight,omitempty"`
	LongForm      string `json:"long_form,omitempty"`
	Evidence      string `json:"evidence,omitempty"`
	EvidenceChars int    `json:"evidence_chars"`
	WordCeiling   int    `json:"word_ceiling"`
	Words         int    `json:"words"`
	Cap           string `json:"cap"`
	Reason        string `json:"reason"`
}

// Older recordings used the evidence version. Their identity and bodies remain unchanged.
func (story Story) Development() int {
	if story.DevelopmentVersion > 0 {
		return story.DevelopmentVersion
	}
	return story.Version
}
func (segment Segment) Development() int {
	if segment.DevelopmentVersion > 0 {
		return segment.DevelopmentVersion
	}
	return segment.StoryVersion
}

type ShowItem struct {
	Coverage    *StationCoverage `json:"coverage,omitempty"`
	Position    int              `json:"position"`
	SegmentID   string           `json:"segment_id"`
	StoryID     string           `json:"story_id"`
	Title       string           `json:"title"`
	Mode        string           `json:"mode"`
	Breaking    bool             `json:"breaking"`
	BridgeAfter []Turn           `json:"bridge_after"`
	Selection   *Selection       `json:"selection,omitempty"`
}

// Selection records the decision when this immutable edition was published.
type Selection struct {
	Judgment      *StoryJudgment `json:"-"`
	MatchedTopics []string       `json:"matched_topics"`
	Publishers    []string       `json:"publishers"`
	AgeHours      float64        `json:"age_hours"`
	Reasons       []string       `json:"reasons"`
	Score         SelectionScore `json:"score"`
}
type SelectionScore struct {
	Importance       float64 `json:"importance"`
	Relevance        float64 `json:"relevance"`
	Freshness        float64 `json:"freshness"`
	Coverage         float64 `json:"coverage"`
	Mode             float64 `json:"mode"`
	SourcePreference float64 `json:"source_preference"`
	DiversityPenalty float64 `json:"diversity_penalty"`
	Total            float64 `json:"total"`
}

type Show struct {
	Hosts               []Host     `json:"hosts"`
	ID                  string     `json:"id"`
	ChannelID           string     `json:"channel_id"`
	CreatedAt           time.Time  `json:"created_at"`
	Writer              string     `json:"writer"`
	ProducerFingerprint string     `json:"producer_fingerprint,omitempty"`
	PipelineRevision    int64      `json:"pipeline_revision,omitempty"`
	Items               []ShowItem `json:"items"`
}

type Heard struct {
	SegmentID   string    `json:"segment_id"`
	CompletedAt time.Time `json:"completed_at"`
}

func Hash(parts ...string) string {
	digest := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(digest[:])[:24]
}

func JSONHash(value any) string { encoded, _ := json.Marshal(value); return Hash(string(encoded)) }

func CanonicalURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("source URL must be an absolute HTTP(S) URL without credentials")
	}
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	query := u.Query()
	for key := range query {
		if strings.HasPrefix(strings.ToLower(key), "utm_") || key == "fbclid" || key == "gclid" {
			query.Del(key)
		}
	}
	u.RawQuery = query.Encode()
	return u.String(), nil
}

func NormalizeArticle(article Article, now time.Time) (Article, error) {
	if article.Type != "" && article.Type != "post" {
		return Article{}, fmt.Errorf("source report type must be an article or post")
	}
	if article.LinkedURL != "" {
		if article.Type != "post" {
			return Article{}, fmt.Errorf("only post reports may link to an article")
		}
		linked, err := CanonicalURL(article.LinkedURL)
		if err != nil || len(linked) > ArticleURLLimit {
			return Article{}, fmt.Errorf("post linked article needs a bounded HTTP(S) URL")
		}
		article.LinkedURL = linked
	}
	canonical, err := CanonicalURL(article.URL)
	if err != nil {
		return Article{}, err
	}
	article.URL = canonical
	article.ID = Hash(canonical)
	if article.AcquisitionScope != "" {
		article.ID = Hash("report", article.AcquisitionScope, canonical)
	}
	article.Title = strings.TrimSpace(article.Title)
	article.Publisher = strings.TrimSpace(article.Publisher)
	article.Excerpt = strings.TrimSpace(article.Excerpt)
	if article.Title == "" || article.Publisher == "" || len([]rune(article.Title)) > 500 || len([]rune(article.Excerpt)) > 4000 || len(article.URL) > ArticleURLLimit {
		return Article{}, fmt.Errorf("source needs a publisher, title and bounded excerpt")
	}
	if article.PublishedAt.IsZero() || article.PublishedAt.After(now.Add(5*time.Minute)) {
		return Article{}, fmt.Errorf("source publication time must be present and not in the future")
	}
	article.PublishedAt = article.PublishedAt.UTC()
	article.RetrievedAt = now.UTC()
	if len(article.Labels) > 12 {
		return Article{}, fmt.Errorf("too many source labels")
	}
	article.Labels = Unique(article.Labels)
	if article.FullerEvidence != nil {
		if err := article.FullerEvidence.Validate(); err != nil {
			return Article{}, err
		}
	}
	return article, nil
}

func Unique(values []string) []string {
	seen := map[string]bool{}
	result := []string{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}
