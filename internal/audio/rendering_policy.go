package audio

import "context"

// DialogueRenderingPolicy pins a stage's request grouping to its frozen
// transport allowance. The missing value is the pre-chunking behavior.
type DialogueRenderingPolicy string

const (
	DialogueSingleRequest DialogueRenderingPolicy = ""
	DialogueChunksV1      DialogueRenderingPolicy = "dialogue-chunks-v1"
)

func (policy DialogueRenderingPolicy) Valid() bool {
	return policy == DialogueSingleRequest || policy == DialogueChunksV1
}

type dialogueRenderingPolicyKey struct{}

// WithDialogueRenderingPolicy carries the durable stage policy through the
// existing shared recording lifetime without changing recording/cache identity.
func WithDialogueRenderingPolicy(ctx context.Context, policy DialogueRenderingPolicy) context.Context {
	return context.WithValue(ctx, dialogueRenderingPolicyKey{}, policy)
}

func dialogueRenderingPolicy(ctx context.Context) DialogueRenderingPolicy {
	if policy, ok := ctx.Value(dialogueRenderingPolicyKey{}).(DialogueRenderingPolicy); ok {
		return policy
	}
	return DialogueChunksV1
}
