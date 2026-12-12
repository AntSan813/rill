package auth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type capacityAccessRepository struct {
	Repository
	AccessRequestRepository
	kind       string
	targetRead chan struct{}
	release    chan struct{}
	mu         sync.Mutex
	attempts   map[string]int
	submitted  int
}

func (r *capacityAccessRepository) RecordAccessRequest(_ context.Context, request AccessRequest) (AccessRequestSubmission, error) {
	r.mu.Lock()
	r.submitted++
	r.mu.Unlock()
	kind := "pending"
	if request.Email == "target@example.test" {
		if r.targetRead != nil {
			close(r.targetRead)
			<-r.release
		}
		kind = r.kind
		if kind == "cooldown" || kind == "dismissed" {
			kind = "pending"
		}
	}
	return AccessRequestSubmission{Request: request, Kind: kind, ReceiptAllowed: true, NoticeAllowed: true}, nil
}

func (r *capacityAccessRepository) ReserveAccessRequestMail(_ context.Context, category, hash string, _ time.Time) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.attempts[hash]++
	if r.kind == "cooldown" && hash == HashSecret("target@example.test") {
		return 0, nil
	}
	return 1, nil
}

func (r *capacityAccessRepository) AccessRequestMailSent(context.Context, int64, string, time.Time) error {
	return nil
}

type accessDeliveryFunc func(context.Context, DeliveryMessage) error

func (f accessDeliveryFunc) Send(ctx context.Context, message DeliveryMessage) error {
	return f(ctx, message)
}

func TestAccessRequestLedgerAdmissionDoesNotRequireDelivery(t *testing.T) {
	for _, scenario := range []string{"admitted_without_mail", "honeypot", "invalid", "peer_limit", "address_limit"} {
		t.Run(scenario, func(t *testing.T) {
			repository := &capacityAccessRepository{attempts: map[string]int{}}
			service := &Service{Repository: repository}
			t.Cleanup(service.Close)
			email, website, peer := "submission@example.test", "", "fixture-peer"
			switch scenario {
			case "honeypot":
				website = "filled"
			case "invalid":
				email = "invalid"
			case "peer_limit":
				for i := range 20 {
					if err := service.AllowAttempt("access-request", peer, fmt.Sprintf("controlled-%d@example.test", i)); err != nil {
						t.Fatal(err)
					}
				}
			case "address_limit":
				for i := range 5 {
					if err := service.AllowAttempt("access-request", fmt.Sprint("controlled-", i), email); err != nil {
						t.Fatal(err)
					}
				}
			}
			err := service.RequestAccess(context.Background(), email, website, peer)
			if scenario == "invalid" {
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatal("invalid address was admitted", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			want := 0
			if scenario == "admitted_without_mail" {
				want = 1
			}
			if repository.submitted != want {
				t.Fatal("synchronous request accounting did not follow admission", repository.submitted, want)
			}
		})
	}
}

func TestAccessRequestCapacityProbeBeforeAddressLookup(t *testing.T) {
	for _, state := range []string{"pending", "invited", "account", "inactive", "cooldown", "dismissed", "limited"} {
		t.Run(state, func(t *testing.T) {
			repository := &capacityAccessRepository{kind: state, targetRead: make(chan struct{}), release: make(chan struct{}), attempts: map[string]int{}}
			service := &Service{Repository: repository, Origin: "https://rill.example"}
			t.Cleanup(service.Close)
			var release sync.Once
			t.Cleanup(func() { release.Do(func() { close(repository.release) }) })
			started := make(chan struct{}, 1)
			service.Delivery = accessDeliveryFunc(func(ctx context.Context, message DeliveryMessage) error {
				if message.To == "occupant@example.test" {
					started <- struct{}{}
					<-ctx.Done()
				}
				return nil
			})
			if err := service.RequestAccess(context.Background(), "occupant@example.test", "", "occupant"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("occupant did not start")
			}
			done := make(chan error, 1)
			go func() { done <- service.RequestAccess(context.Background(), "target@example.test", "", "target") }()
			select {
			case <-repository.targetRead:
			case <-time.After(5 * time.Second):
				t.Fatal("target did not reach its address lookup")
			}
			if len(service.accessRequestSlots) != 2 {
				t.Error("target did not reserve background capacity before its address lookup")
			}
			if err := service.RequestAccess(context.Background(), "probe@example.test", "", "probe"); err != nil {
				t.Error(err)
			}
			release.Do(func() { close(repository.release) })
			if err := <-done; err != nil {
				t.Error(err)
			}
			service.Close()
			repository.mu.Lock()
			defer repository.mu.Unlock()
			if repository.attempts[HashSecret("probe@example.test")] != 0 {
				t.Error("probe job was admitted while the target should occupy the final slot")
			}
		})
	}
}

func TestAccessRequestCapacityProbeAfterMailDecision(t *testing.T) {
	for _, state := range []string{"pending", "invited", "account", "inactive", "cooldown", "dismissed", "limited"} {
		t.Run(state, func(t *testing.T) {
			repository := &capacityAccessRepository{kind: state, attempts: map[string]int{}}
			service := &Service{Repository: repository, Origin: "https://rill.example"}
			t.Cleanup(service.Close)
			service.Delivery = accessDeliveryFunc(func(ctx context.Context, message DeliveryMessage) error {
				if message.To == "occupant@example.test" {
					<-ctx.Done()
				}
				return nil
			})
			for _, name := range []string{"occupant", "target"} {
				if err := service.RequestAccess(context.Background(), name+"@example.test", "", name); err != nil {
					t.Fatal(err)
				}
				if name == "target" {
					// A skipped or immediately successful target must not release
					// capacity when its address-specific work finishes.
					time.Sleep(25 * time.Millisecond)
					if len(service.accessRequestSlots) != 2 {
						t.Error("target released its capacity lease early")
					}
				}
			}
			if err := service.RequestAccess(context.Background(), "probe@example.test", "", "probe"); err != nil {
				t.Fatal(err)
			}
			service.Close()
			repository.mu.Lock()
			defer repository.mu.Unlock()
			if repository.submitted != 3 || repository.attempts[HashSecret("probe@example.test")] != 0 {
				t.Fatal("probe job was not dropped uniformly after the target's mail decision")
			}
		})
	}
}

func TestAccessRequestCapacityLeasesExpire(t *testing.T) {
	repository := &capacityAccessRepository{kind: "invited", attempts: map[string]int{}}
	service := &Service{Repository: repository, Origin: "https://rill.example"}
	t.Cleanup(service.Close)
	canceled := make(chan struct{})
	releaseCleanup := make(chan struct{})
	var release sync.Once
	defer release.Do(func() { close(releaseCleanup) })
	var firstJob context.Context
	service.Delivery = accessDeliveryFunc(func(ctx context.Context, message DeliveryMessage) error {
		if message.To == "first@example.test" {
			firstJob = ctx
			<-ctx.Done()
			close(canceled)
			<-releaseCleanup
			return ctx.Err()
		}
		return nil
	})
	for _, name := range []string{"first", "target"} {
		if err := service.RequestAccess(context.Background(), name+"@example.test", "", name); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-canceled:
		if firstJob.Err() != context.DeadlineExceeded {
			t.Fatal("capacity lease ended before its deadline")
		}
	case <-time.After(accessRequestJobWindow + time.Second):
		t.Fatal("delivery was not canceled at the job deadline")
	}
	// The first worker deliberately remains in cancellation cleanup. Logical
	// capacity must still return on the deadline, independently of that work.
	expires := time.NewTimer(time.Second)
	defer expires.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for len(service.accessRequestSlots) != 0 {
		select {
		case <-poll.C:
		case <-expires.C:
			t.Fatal("delivery cleanup retained capacity after the fixed lease expired")
		}
	}
	for _, name := range []string{"probe-one", "probe-two"} {
		if err := service.RequestAccess(context.Background(), name+"@example.test", "", name); err != nil {
			t.Fatal(err)
		}
	}
	if len(service.accessRequestSlots) != 2 {
		t.Fatal("expired leases did not admit two new workers")
	}
	release.Do(func() { close(releaseCleanup) })
	service.Close()
}
