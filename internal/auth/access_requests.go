package auth

import (
	"context"
	"errors"
	"time"
)

const (
	AccessRequestReceipt   = "access_request_receipt"
	AccessRequestNotice    = "access_request_notice"
	AccessAlreadyGranted   = "access_already_granted"
	AccessSubmissionDaily  = 200
	AccessSubmissionHourly = 100
	AccessNoticeHourly     = 100
	accessRequestJobWindow = 10 * time.Second
)

type AccessRequest struct {
	ID               string     `json:"id"`
	Email            string     `json:"email"`
	Status           string     `json:"status"`
	FirstRequestedAt time.Time  `json:"first_requested_at"`
	LastRequestedAt  time.Time  `json:"last_requested_at"`
	ReceiptSentAt    *time.Time `json:"receipt_sent_at,omitempty"`
	DecidedAt        *time.Time `json:"decided_at,omitempty"`
	DecidedBy        string     `json:"decided_by,omitempty"`
	InvitationID     string     `json:"invitation_id,omitempty"`
}

type AccessRequestSubmission struct {
	Request        AccessRequest
	New            bool
	Kind           string
	Administrators []string
	ReceiptAllowed bool
	NoticeAllowed  bool
}

type AccessRequestList struct {
	Requests []AccessRequest `json:"requests"`
	Total    int             `json:"total"`
}

type AccessRequestRepository interface {
	RecordAccessRequest(context.Context, AccessRequest) (AccessRequestSubmission, error)
	AccessRequests(context.Context) (AccessRequestList, error)
	AccessRequest(context.Context, string) (AccessRequest, error)
	ReserveAccessRequestMail(context.Context, string, string, time.Time) (int64, error)
	AccessRequestMailSent(context.Context, int64, string, time.Time) error
	ProvisionAccessRequestInvitation(context.Context, string, string, Account, Invitation, string) (Account, Invitation, error)
	DismissAccessRequest(context.Context, string, string, time.Time) (AccessRequest, error)
}

func (s *Service) accessRequests() (AccessRequestRepository, error) {
	repo, ok := s.Repository.(AccessRequestRepository)
	if !ok {
		return nil, ErrDeliveryUnavailable
	}
	return repo, nil
}

func (s *Service) RequestAccess(ctx context.Context, email, website, peer string) error {
	if website != "" {
		_ = s.AllowAttempt("access-request", peer, email)
		return nil
	}
	canonical, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	if err = s.AllowAttempt("access-request", peer, canonical); err != nil {
		if errors.Is(err, ErrRateLimited) {
			return nil
		}
		return err
	}
	repo, err := s.accessRequests()
	if err != nil {
		return err
	}
	secret, err := randomSecret()
	if err != nil {
		return err
	}
	now := s.now()
	var mail chan<- AccessRequestSubmission
	if s.Delivery != nil {
		mail = s.accessRequestMail(repo, canonical)
	}
	result, err := repo.RecordAccessRequest(ctx, AccessRequest{ID: "request-" + HashSecret(secret)[:32], Email: canonical, Status: "pending", FirstRequestedAt: now, LastRequestedAt: now})
	if mail != nil {
		if err != nil {
			result = AccessRequestSubmission{}
		}
		mail <- result
	}
	return err
}

// Admission precedes address lookup. Each job leases one slot for the same
// fixed window, including skipped/failed mail, so early completion cannot admit
// another address's probe. The same window bounds all I/O and notice fanout.
// Shutdown cancels both this pool and the independent recovery pool.
func (s *Service) accessRequestMail(repo AccessRequestRepository, email string) chan<- AccessRequestSubmission {
	s.initSecurity()
	s.recoveryMu.Lock()
	if s.recoveryClosed {
		s.recoveryMu.Unlock()
		return nil
	}
	select {
	case s.accessRequestSlots <- struct{}{}:
	default:
		s.recoveryMu.Unlock()
		return nil
	}
	ctx, cancel := context.WithTimeout(s.recoveryContext, accessRequestJobWindow)
	results := make(chan AccessRequestSubmission, 1)
	s.accessRequestWork.Add(2)
	s.recoveryMu.Unlock()
	// Lease expiry must not wait for address-dependent I/O cancellation cleanup.
	go func() {
		defer s.accessRequestWork.Done()
		<-ctx.Done()
		cancel()
		<-s.accessRequestSlots
	}()
	go func() {
		defer s.accessRequestWork.Done()
		var result AccessRequestSubmission
		select {
		case result = <-results:
		case <-ctx.Done():
			return
		}
		if result.ReceiptAllowed {
			switch result.Kind {
			case "pending":
				s.sendAccessRequestMail(ctx, repo, "receipt", result.Request.ID, DeliveryMessage{Kind: AccessRequestReceipt, To: email, Link: s.Origin + "/sign-in"})
			case "account":
				s.sendAccessRequestMail(ctx, repo, "receipt", "", DeliveryMessage{Kind: AccessAlreadyGranted, To: email, Link: s.Origin + "/sign-in"})
			}
		}
		if result.New && result.NoticeAllowed {
			for _, administrator := range result.Administrators {
				s.sendAccessRequestMail(ctx, repo, "admin_notice", "", DeliveryMessage{Kind: AccessRequestNotice, To: administrator, Email: email, Link: s.Origin + "/admin/accounts"})
			}
		}
	}()
	return results
}

func (s *Service) sendAccessRequestMail(ctx context.Context, repo AccessRequestRepository, category, requestID string, message DeliveryMessage) {
	reservation, err := repo.ReserveAccessRequestMail(ctx, category, HashSecret(message.To), s.now())
	if err != nil || reservation == 0 {
		return
	}
	if s.send(ctx, message) == nil {
		_ = repo.AccessRequestMailSent(ctx, reservation, requestID, s.now())
	}
}

func (s *Service) InviteAccessRequest(ctx context.Context, actor, id string) (InvitationDelivery, error) {
	repo, err := s.accessRequests()
	if err != nil {
		return InvitationDelivery{}, err
	}
	request, err := repo.AccessRequest(ctx, id)
	if err != nil {
		return InvitationDelivery{}, err
	}
	if request.Status != "pending" {
		return InvitationDelivery{}, ErrConflict
	}
	delivery := "copy"
	if s.Delivery != nil {
		delivery = "email"
	}
	return s.issueInvitation(ctx, actor, InvitationRequest{Email: request.Email, DurationDays: 30, ExpiresInHours: 168, Delivery: delivery}, id)
}
