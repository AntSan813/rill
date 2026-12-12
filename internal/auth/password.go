package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// OWASP's Argon2id minimum: 19 MiB, two passes, one lane. Concurrency is
// separately bounded, so attacker-controlled requests cannot multiply memory.
const passwordMemory = 19 * 1024
const passwordIterations = 2
const passwordParallelism = 1
const passwordHashPrefix = "$argon2id$v=19$m=19456,t=2,p=1$"
const dummyPasswordHash = passwordHashPrefix + "MDEyMzQ1Njc4OWFiY2RlZg$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func (s *Service) initSecurity() {
	s.securityOnce.Do(func() {
		s.passwordSlots = make(chan struct{}, 2)
		s.recoverySlots = make(chan struct{}, 2)
		s.accessRequestSlots = make(chan struct{}, 2)
		s.recoveryContext, s.recoveryCancel = context.WithCancel(context.Background())
		s.limits.entries = make(map[string]limitEntry)
	})
}

// Close cancels bounded recovery and notice deliveries during shutdown.
func (s *Service) Close() {
	s.initSecurity()
	s.recoveryMu.Lock()
	s.recoveryClosed = true
	s.recoveryCancel()
	s.recoveryMu.Unlock()
	s.recoveryWork.Wait()
	s.accessRequestWork.Wait()
	s.reportNoticeWork.Wait()
}
func (s *Service) passwordSlot(ctx context.Context) (func(), error) {
	s.initSecurity()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case s.passwordSlots <- struct{}{}:
		return func() { <-s.passwordSlots }, nil
	default:
		return nil, ErrBusy
	}
}

func validatePassword(value string) error {
	if !utf8.ValidString(value) || len(value) > 512 || utf8.RuneCountInString(value) < 15 || utf8.RuneCountInString(value) > 128 {
		return ErrInvalidInput
	}
	return nil
}
func (s *Service) hashPassword(ctx context.Context, value string) (string, error) {
	if err := validatePassword(value); err != nil {
		return "", err
	}
	release, err := s.passwordSlot(ctx)
	if err != nil {
		return "", err
	}
	defer release()
	var salt [16]byte
	if _, err = rand.Read(salt[:]); err != nil {
		return "", err
	}
	digest := argon2.IDKey([]byte(value), salt[:], passwordIterations, passwordMemory, passwordParallelism, 32)
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%s$%s", passwordHashPrefix, base64.RawStdEncoding.EncodeToString(salt[:]), base64.RawStdEncoding.EncodeToString(digest)), nil
}
func (s *Service) verifyPassword(ctx context.Context, value, encoded string) (bool, error) {
	if !utf8.ValidString(value) || len(value) > 512 || utf8.RuneCountInString(value) > 128 {
		return false, nil
	}
	// Only accepted, bounded parameters can select allocation/work. Do not use
	// arbitrary costs from a malformed/corrupted credential record.
	if !strings.HasPrefix(encoded, passwordHashPrefix) {
		encoded = dummyPasswordHash
	}
	parts := strings.Split(strings.TrimPrefix(encoded, passwordHashPrefix), "$")
	if len(parts) != 2 {
		return false, ErrUnauthorized
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[0])
	if err != nil || len(salt) != 16 {
		return false, ErrUnauthorized
	}
	wanted, err := base64.RawStdEncoding.DecodeString(parts[1])
	if err != nil || len(wanted) != 32 {
		return false, ErrUnauthorized
	}
	release, err := s.passwordSlot(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	actual := argon2.IDKey([]byte(value), salt, passwordIterations, passwordMemory, passwordParallelism, 32)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return subtle.ConstantTimeCompare(actual, wanted) == 1, nil
}

// AllowAttempt uses the peer resolved by the HTTP boundary. Both the peer and
// identifier are hashed before storage; entries and password work are bounded.
// Limits are single-process admission protection, not commercial quotas.
func (s *Service) AllowAttempt(operation, peer, identifier string) error {
	s.initSecurity()
	now := s.now()
	window, peerMax, identityMax := 15*time.Minute, 60, 12
	if operation == "forgot" || operation == "access-request" {
		window, peerMax, identityMax = time.Hour, 20, 5
	}
	keys := []string{operation + ":peer:" + HashSecret(peer), operation + ":identity:" + HashSecret(strings.ToLower(strings.TrimSpace(identifier)))}
	maximums := []int{peerMax, identityMax}
	s.limits.mu.Lock()
	defer s.limits.mu.Unlock()
	s.limits.expireLocked(now)
	missing := 0
	for _, key := range keys {
		if _, ok := s.limits.entries[key]; !ok {
			missing++
		}
	}
	if value := s.limits.entries[keys[0]]; value.Count >= maximums[0] || len(s.limits.entries)+missing > RequestLimitKeysMax {
		return ErrRateLimited
	}
	// The peer pays for every attempt, including one its identifier limit then
	// refuses, so what a peer may do next never reveals another identifier's
	// recent activity.
	for i, key := range keys {
		value, ok := s.limits.entries[key]
		if ok && value.Count >= maximums[i] {
			return ErrRateLimited
		}
		if !ok {
			value.Until = now.Add(window)
		}
		value.Count++
		s.limits.entries[key] = value
	}
	return nil
}
