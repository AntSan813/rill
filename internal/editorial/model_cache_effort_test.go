package editorial

import (
	"context"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func effortCacheContext(role domain.AIRole, effort string) context.Context {
	return providers.WithSnapshot(context.Background(), providers.Snapshot{
		Text:    providers.Preview{},
		Efforts: map[domain.AIRole]string{role: effort},
	})
}

func TestRoleCacheEffortPreservesDefaultAndSeparatesExplicitValues(t *testing.T) {
	p := &Producer{}
	for _, role := range domain.TextRoles() {
		t.Run(string(role), func(t *testing.T) {
			base := p.RoleFingerprint(effortCacheContext(role, ""), role)
			if got := p.RoleFingerprint(effortCacheContext(role, "default"), role); got != base {
				t.Error("default effort changed the historical role identity")
			}
			low := p.RoleFingerprint(effortCacheContext(role, "low"), role)
			high := p.RoleFingerprint(effortCacheContext(role, "high"), role)
			if low == base || high == base || low == high {
				t.Fatal("role identity ignored explicit effort")
			}
		})
	}
}

func TestDialogueCacheEffortIncludesOnlyWriterAndReviewer(t *testing.T) {
	p := &Producer{}
	channel := domain.DefaultChannel()
	base := p.dialogueFingerprintContext(effortCacheContext(domain.RoleWriter, ""), channel)
	if base != dialogueFingerprint(channel, providers.Preview{}.Info()) {
		t.Fatal("empty effort changed the historical dialogue identity")
	}
	for _, role := range domain.TextRoles() {
		t.Run(string(role), func(t *testing.T) {
			if got := p.dialogueFingerprintContext(effortCacheContext(role, "default"), channel); got != base {
				t.Error("default effort changed the historical dialogue identity")
			}
			low := p.dialogueFingerprintContext(effortCacheContext(role, "low"), channel)
			high := p.dialogueFingerprintContext(effortCacheContext(role, "high"), channel)
			writes := role == domain.RoleWriter || role == domain.RoleReviewer
			if (low != base) != writes || (high != low) != writes {
				t.Fatal("dialogue identity ignored applicable effort or included an unrelated role")
			}
		})
	}
}

func TestSegueCacheEffortPreservesDefaultAndSeparatesExplicitValues(t *testing.T) {
	p := &Producer{}
	channel := domain.DefaultChannel()
	from := domain.Segment{ID: "from", Title: "Benchmarks", Turns: []domain.Turn{{Text: "Published benchmark results."}}}
	to := domain.Segment{ID: "to", Title: "Robotics", Turns: []domain.Turn{{Text: "Published robotics research."}}}
	key := func(effort string) string {
		plan, err := p.PlanTransitionContext(effortCacheContext(domain.RoleSegue, effort), channel.ID, from, to, channel.Hosts, 0, providers.DisabledSpeech{}.Info())
		if err != nil {
			t.Fatal(err)
		}
		return plan.Key
	}
	base := key("")
	if key("default") != base {
		t.Error("default effort discarded the historical segue cache identity")
	}
	if key("low") == base || key("high") == base || key("low") == key("high") {
		t.Fatal("segue identity ignored explicit effort")
	}
}

func TestWorkflowModelSnapshotRetainsRoleEffort(t *testing.T) {
	pair := providers.Snapshot{Text: providers.Preview{}, Speech: providers.DisabledSpeech{}, Efforts: map[domain.AIRole]string{domain.RoleWriter: "low"}}
	saved := providers.DescribeWorkflowModels(pair)
	if saved.Roles[domain.RoleWriter].Effort != "low" || !saved.Matches(pair) {
		t.Fatal("workflow receipt did not freeze the original effort")
	}
	changed := pair
	changed.Efforts = map[domain.AIRole]string{domain.RoleWriter: "high"}
	if saved.Matches(changed) || saved.Roles[domain.RoleWriter].Effort != "low" {
		t.Fatal("workflow receipt reused or mutated an operation with different effort")
	}
}
