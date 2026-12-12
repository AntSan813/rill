package domain

import "time"

// WebsiteLink is the immutable first observation and page cache for one
// listing. It is transport state; only emitted Articles become evidence.
type WebsiteLink struct {
	URL         string    `json:"-"`
	FirstSeen   time.Time `json:"first_seen"`
	Baseline    bool      `json:"baseline"`
	Status      string    `json:"status"`
	Failure     string    `json:"failure,omitempty"`
	Title       string    `json:"title,omitempty"`
	Excerpt     string    `json:"excerpt,omitempty"`
	PublishedAt time.Time `json:"published_at,omitzero"`
	Attempts    int       `json:"attempts"`
	NextAttempt time.Time `json:"next_attempt,omitzero"`
}
