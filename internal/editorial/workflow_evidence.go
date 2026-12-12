package editorial

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/store"
)

// dialoguePublication retains immutable publication provenance and the writing
// policy alongside the bounded writer input. Words is filled only once the
// validated result is available; every other length field stays frozen.
type dialoguePublication struct {
	Input                  json.RawMessage
	Length                 *domain.SegmentLength
	WritingEvidenceVersion string
}

// A legacy receipt can finish after the policy rollout, but its older result
// must not occupy the current cache and prevent the replacement from running.
func frozenWritingCacheKey(key string, spec *DialogueSpec) string {
	if spec != nil && spec.WritingEvidenceVersion != writingEvidenceVersion {
		return domain.Hash("frozen-writing-cache-v1", key, domain.JSONHash(spec))
	}
	return key
}

func (publication dialoguePublication) finish(segment *domain.Segment, words int) {
	if publication.Length != nil {
		length := *publication.Length
		length.Words = words
		segment.Length = &length
	}
	segment.WritingEvidenceVersion = publication.WritingEvidenceVersion
	if publication.WritingEvidenceVersion == "formats-v1" {
		var input struct {
			Channel domain.Channel `json:"channel"`
		}
		if json.Unmarshal(publication.Input, &input) == nil {
			segment.FormatShortlist = append([]string{}, input.Channel.CurationSettings().AllowedFormats...)
		}
	}
}

// New receipts freeze publication provenance separately from bounded model
// input. Older receipts contain only modelCapture's fields. Recover their
// provenance from a matching historical report, never from newer source text
// or by putting connector IDs back into the writer's citation namespace.
func (p *Producer) workflowPublicationInput(ctx context.Context, channel domain.Channel, spec DialogueSpec) (json.RawMessage, error) {
	if len(spec.PublicationInput) > 0 {
		return spec.PublicationInput, nil
	}
	var kind struct {
		Story  *domain.Story       `json:"story"`
		Target *domain.FrameTarget `json:"target"`
	}
	if json.Unmarshal(spec.Input, &kind) != nil {
		return nil, ErrListeningSelectionChanged
	}
	if kind.Story != nil {
		var brief providers.Brief
		if json.Unmarshal(spec.Input, &brief) != nil {
			return nil, ErrListeningSelectionChanged
		}
		if err := p.restoreWorkflowCaptures(ctx, channel, brief.Story.Sources); err != nil {
			return nil, err
		}
		for i := range brief.Memories {
			if err := p.restoreWorkflowCaptures(ctx, channel, brief.Memories[i].Sources); err != nil {
				return nil, err
			}
		}
		if brief.Previous != nil {
			if err := p.restoreWorkflowCaptures(ctx, channel, brief.Previous.Sources); err != nil {
				return nil, err
			}
		}
		return json.Marshal(brief)
	}
	if kind.Target != nil {
		var input frameWritingInput
		if json.Unmarshal(spec.Input, &input) != nil {
			return nil, ErrListeningSelectionChanged
		}
		if err := p.restoreWorkflowCaptures(ctx, channel, input.Target.Story.Sources); err != nil {
			return nil, err
		}
		for i := range input.History {
			if err := p.restoreWorkflowCaptures(ctx, channel, input.History[i].Story.Sources); err != nil {
				return nil, err
			}
		}
		return json.Marshal(input)
	}
	return nil, ErrListeningSelectionChanged
}

func (p *Producer) restoreWorkflowCaptures(ctx context.Context, channel domain.Channel, reports []domain.Article) error {
	for i, report := range reports {
		if report.FullerEvidence == nil || report.FullerEvidence.SourceID != "" {
			continue
		}
		reader, ok := p.Store.(interface {
			Report(context.Context, string) (store.ReportDetail, error)
		})
		if !ok {
			return ErrListeningSelectionChanged
		}
		detail, err := reader.Report(ctx, report.ID)
		if errors.Is(err, store.ErrNotFound) {
			return ErrListeningSelectionChanged
		}
		if err != nil {
			return err
		}
		found := false
		for _, version := range detail.Versions {
			restored, matches := legacyWorkflowCapture(report, version.Report)
			if !matches {
				continue
			}
			allowed, err := p.scopeStories(ctx, channel, []domain.Story{{AcquisitionScope: restored.AcquisitionScope, Sources: []domain.Article{restored}}})
			if err != nil {
				return err
			}
			if len(allowed) == 1 && evidenceFingerprint(allowed[0].Sources) == evidenceFingerprint([]domain.Article{restored}) {
				reports[i], found = restored, true
				break
			}
		}
		if !found {
			return ErrListeningSelectionChanged
		}
	}
	return nil
}

func legacyWorkflowCapture(frozen, historical domain.Article) (domain.Article, bool) {
	if historical.FullerEvidence == nil || historical.FullerEvidence.Validate() != nil || !strings.HasPrefix(historical.Excerpt, frozen.Excerpt) {
		return frozen, false
	}
	// The model budget can shorten excerpts and mark capture text truncated.
	// Every other frozen field, including capture clocks and outcomes, must
	// match the historical version. No new substantive text enters the brief.
	model := modelCapture(*historical.FullerEvidence)
	if frozen.FullerEvidence.Truncated && strings.HasPrefix(model.Text, frozen.FullerEvidence.Text) {
		model.Text, model.Truncated = frozen.FullerEvidence.Text, true
	}
	if domain.JSONHash(model) != domain.JSONHash(frozen.FullerEvidence) {
		return frozen, false
	}
	comparable := historical
	comparable.Excerpt, comparable.FullerEvidence = frozen.Excerpt, &model
	if evidenceFingerprint([]domain.Article{comparable}) != evidenceFingerprint([]domain.Article{frozen}) {
		return frozen, false
	}
	capture := *historical.FullerEvidence
	capture.Text, capture.Truncated = model.Text, model.Truncated
	if capture.HasText() {
		capture.TextSHA256 = domain.SHA256Bytes([]byte(capture.Text))
	}
	frozen.FullerEvidence = &capture
	return frozen, true
}
