package domain

import "time"

const (
	CreatorTokenDefaultDays = 30
	CreatorTokenMaximumDays = 90
	CreatorTokenActiveLimit = 5
)

type CreatorTokenStatus string

const (
	CreatorTokenActive      CreatorTokenStatus = "active"
	CreatorTokenExpired     CreatorTokenStatus = "expired"
	CreatorTokenRevoked     CreatorTokenStatus = "revoked"
	CreatorTokenInvalidated CreatorTokenStatus = "invalidated"
)

// CreatorToken is safe credential metadata. Secrets and account identities are
// deliberately absent; an issue operation returns its secret separately once.
type CreatorToken struct {
	ID              string             `json:"id"`
	StationID       string             `json:"station_id"`
	Name            string             `json:"name"`
	AllowGeneration bool               `json:"allow_generation"`
	Revision        int                `json:"revision"`
	Status          CreatorTokenStatus `json:"status"`
	CreatedAt       time.Time          `json:"created_at"`
	ExpiresAt       time.Time          `json:"expires_at"`
	RevokedAt       *time.Time         `json:"revoked_at,omitempty"`
}

type CreatorTokenRequest struct {
	Name            string `json:"name"`
	ExpiresInDays   int    `json:"expires_in_days,omitempty"`
	AllowGeneration bool   `json:"allow_generation,omitempty"`
}
