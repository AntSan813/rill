package editorial

import (
	"context"
	"testing"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
)

func TestDialogueFingerprintIncludesOnlyWritingAndReviewInstructions(t *testing.T) {
	state := providers.InitialModelState(providers.Preview{}.Info(), providers.DisabledSpeech{}.Info())
	runtime, err := providers.NewRuntime(nil, providers.Config{TextProvider: "preview", SpeechProvider: "none", OpenAIKey: "fixture"}, nil, nil, nil, providers.ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech}, state)
	if err != nil {
		t.Fatal(err)
	}
	p := &Producer{Models: runtime}
	channel := domain.DefaultChannel()
	ctx := p.PinModels(context.Background())
	base := p.dialogueFingerprintContext(ctx, channel)
	for _, role := range []domain.AIRole{domain.RoleWriter, domain.RoleReviewer, domain.RoleAssistant} {
		pair, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{role: {AdditionalInstructions: "Distinct role instructions."}})
		if err != nil {
			t.Fatal(err)
		}
		runtime.Publish(runtime.Current().Revision+1, pair, state.SpeechIdentities)
		key := p.dialogueFingerprintContext(context.Background(), channel)
		if (key != base) != (role != domain.RoleAssistant) {
			t.Fatal("dialogue cache ignored applicable instructions or included unrelated ones", role)
		}
		if p.dialogueFingerprintContext(ctx, channel) != base {
			t.Fatal("saved instructions changed a pinned cache identity")
		}
	}
	custom := domain.ModelSelection{Provider: "openai", Model: "independent-reviewer"}
	pair, err := runtime.PrepareRoles(state.Text, state.Speech, map[domain.AIRole]domain.RoleModelSettings{domain.RoleReviewer: {Model: &custom}})
	if err != nil {
		t.Fatal(err)
	}
	runtime.Publish(9, pair, state.SpeechIdentities)
	if p.dialogueFingerprintContext(context.Background(), channel) == base {
		t.Fatal("reviewer model missing from approved-script cache")
	}
}
