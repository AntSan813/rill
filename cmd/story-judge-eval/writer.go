package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/editorial/limits"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/research/storyjudgeeval"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

// Only caller-owned frozen inputs are accepted. No application database is
// opened; source text and reviewer objections are never exported. Final
// dialogue is exported only through the explicit private transcript option.
type writerInput struct {
	ID   string                 `json:"id"`
	Spec editorial.DialogueSpec `json:"spec"`
}
type writerInputs struct {
	Version int           `json:"version"`
	Inputs  []writerInput `json:"inputs"`
}
type writerCandidate struct {
	ID       string                   `json:"id"`
	Settings domain.RoleModelSettings `json:"settings"`
	Policy   string                   `json:"policy,omitempty"`
}

func (candidate writerCandidate) policy() string {
	if candidate.Policy == "" {
		return "frozen"
	}
	return candidate.Policy
}

type writerComparison struct {
	Version   int                            `json:"version"`
	Providers []providers.ProviderDefinition `json:"providers,omitempty"`
	Reviewer  domain.RoleModelSettings       `json:"reviewer"`
	Writers   []writerCandidate              `json:"writers"`
}

type writerTranscript struct {
	Variant    string             `json:"variant"`
	Policy     string             `json:"policy"`
	InputID    string             `json:"input_id"`
	SpecSHA256 string             `json:"spec_sha256"`
	Passed     bool               `json:"passed"`
	Error      string             `json:"error"`
	Skipped    bool               `json:"skipped,omitempty"`
	SkipReason string             `json:"skip_reason,omitempty"`
	Words      int                `json:"words"`
	Dialogue   providers.Dialogue `json:"dialogue"`
}

var writerEvalID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

func loadWriterInputs(data []byte) (writerInputs, error) {
	var inputs writerInputs
	if err := json.Unmarshal(data, &inputs); err != nil || inputs.Version != 1 || len(inputs.Inputs) == 0 || len(inputs.Inputs) > 1000 {
		return inputs, fmt.Errorf("inputs requires version 1 and 1-1000 frozen DialogueSpec items")
	}
	seen := map[string]bool{}
	for i := range inputs.Inputs {
		item := &inputs.Inputs[i]
		spec := item.Spec
		readablePolicy := spec.SupportsWritingPolicy()
		if !writerEvalID.MatchString(item.ID) || seen[item.ID] || !readablePolicy || !json.Valid(spec.Input) || string(spec.Input) == "null" || len(spec.CitationIDs) == 0 || len(spec.Channel.Hosts) != 2 || !spec.Channel.CurationSettings().ValidPresentation() || spec.MaxWords < 1 || spec.MaxWords > limits.ScriptWordCeiling || strings.TrimSpace(spec.Instructions) == "" || strings.TrimSpace(spec.ReviewInstructions) == "" {
			return inputs, fmt.Errorf("invalid frozen input %d: unique opaque ID, supported policy/cast, citations, instructions and 1-%d max_words are required", i+1, limits.ScriptWordCeiling)
		}
		seen[item.ID] = true
		// The controlled comparison evaluates today's allocation on identical
		// stored evidence, rather than repeating an old starvation limit.
		item.Spec = spec.WithCurrentOutputBudget()
	}
	return inputs, nil
}

func validateWriterComparison(comparison writerComparison) error {
	if comparison.Version != 1 || len(comparison.Writers) < 2 || len(comparison.Writers) > 20 {
		return fmt.Errorf("comparison requires version 1 and 2-20 writer variants")
	}
	seen := map[string]bool{}
	definitions := map[string]providers.ProviderDefinition{}
	for _, definition := range comparison.Providers {
		if _, duplicate := definitions[definition.ID]; duplicate || providers.ValidateProviderDefinition(definition, false) != nil {
			return fmt.Errorf("comparison has invalid or duplicate provider definitions")
		}
		definitions[definition.ID] = definition
	}
	validate := func(value domain.RoleModelSettings) error {
		if value.Model == nil || value.Model.Provider == "preview" || !domain.ValidModelSelection(*value.Model, true) {
			return fmt.Errorf("writer and reviewer selections require an explicit generated model")
		}
		if _, err := domain.NormalizeModelRoles(map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: value}); err != nil {
			return err
		}
		apiType := value.Model.Provider
		if definition, ok := definitions[value.Model.Provider]; ok {
			apiType = definition.APIType
		}
		return providers.ValidateEffort(apiType, value.Model.Model, value.Effort)
	}
	if err := validate(comparison.Reviewer); err != nil {
		return fmt.Errorf("reviewer: %w", err)
	}
	for _, candidate := range comparison.Writers {
		if !writerEvalID.MatchString(candidate.ID) || seen[candidate.ID] {
			return fmt.Errorf("writer variants need unique opaque IDs")
		}
		seen[candidate.ID] = true
		if candidate.policy() != "frozen" && candidate.policy() != "current" {
			return fmt.Errorf("writer %s: policy must be frozen or current", candidate.ID)
		}
		if err := validate(candidate.Settings); err != nil {
			return fmt.Errorf("writer %s: %w", candidate.ID, err)
		}
	}
	return nil
}

func runWriter(ctx context.Context, args []string, output io.Writer) error {
	return runWriterWithConfig(ctx, args, output, providers.ConfigFromEnv())
}

func runWriterWithConfig(ctx context.Context, args []string, output io.Writer, config providers.Config) error {
	return runWriterWithClient(ctx, args, output, config, nil)
}

func runWriterWithClient(ctx context.Context, args []string, output io.Writer, config providers.Config, client *http.Client) error {
	flags := flag.NewFlagSet("story-judge-eval -mode writer", flag.ContinueOnError)
	flags.SetOutput(output)
	inputsPath := flags.String("inputs", "", "private JSON containing frozen production DialogueSpec inputs")
	comparisonPath := flags.String("comparison", "", "writer variants with frozen (default) or current policy, fixed reviewer and provider entries JSON; required for live runs")
	out := flags.String("out", "", "new private directory for redacted report.json, report.md and isolated usage.sqlite")
	transcripts := flags.Bool("transcripts", false, "also write private transcripts.jsonl with each final generated dialogue (never source evidence) to the output directory")
	dry := flags.Bool("dry-run", false, "closed synthetic transport; no key or network")
	live := flags.Bool("live", false, "explicitly permit real API requests for this comparison")
	fixturesPath := flags.String("fixtures", "", "optional synthetic response sequence JSON; requires dry-run")
	pricingPath := flags.String("pricing", "", "versioned explicit prices or Costs API response")
	budgetUSD := flags.String("budget-usd", "", "required positive estimated-dollar allowance for isolated live calls")
	timeout := flags.Duration("timeout", 3*time.Minute, "deadline per complete writer/checker pipeline, up to ten minutes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *inputsPath == "" || *out == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: story-judge-eval -mode writer -inputs private.json -out new-directory [-dry-run | -live -comparison variants.json -budget-usd amount]")
	}
	if *dry == *live {
		return fmt.Errorf("select exactly one of dry-run or live; live API requests require an explicit live flag")
	}
	if *timeout <= 0 || *timeout > 10*time.Minute {
		return fmt.Errorf("pipeline timeout must be positive and at most ten minutes")
	}
	if !*dry && *fixturesPath != "" {
		return fmt.Errorf("fixtures requires dry-run")
	}
	data, err := os.ReadFile(*inputsPath)
	if err != nil {
		return err
	}
	inputs, err := loadWriterInputs(data)
	if err != nil {
		return err
	}
	pricing, err := loadPricing(*pricingPath)
	if err != nil {
		return err
	}
	var comparison writerComparison
	var comparisonData, fixtureData []byte
	var budget *usage.MicroUSD
	if *dry {
		comparison, config = fixtureWriterComparison()
		if *comparisonPath != "" {
			comparisonData, err = os.ReadFile(*comparisonPath)
			if err != nil {
				return err
			}
			if err := json.Unmarshal(comparisonData, &comparison); err != nil {
				return err
			}
		}
		if err := validateWriterComparison(comparison); err != nil {
			return err
		}
		budgetValue := usage.MicroUSD(10_000_000)
		budget = &budgetValue
		fixtureData, err = defaultWriterFixtures(inputs, comparison)
		if err != nil {
			return err
		}
		if *fixturesPath != "" {
			fixtureData, err = os.ReadFile(*fixturesPath)
			if err != nil {
				return err
			}
		}
		client, err = writerFixtureClient(fixtureData)
		if err != nil {
			return err
		}
		for _, rate := range fixtureWriterRates(comparison) {
			found := false
			for _, existing := range pricing.Rates {
				found = found || existing.Key() == rate.Key()
			}
			if !found {
				pricing.Rates = append(pricing.Rates, rate)
			}
		}
		if comparisonData == nil {
			comparisonData, _ = json.Marshal(comparison)
		}
	} else {
		if *comparisonPath == "" {
			return fmt.Errorf("live writer comparison requires a comparison file")
		}
		budget, err = budgetDollars(*budgetUSD)
		if err != nil {
			return err
		}
		comparisonData, err = os.ReadFile(*comparisonPath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(comparisonData, &comparison); err != nil {
			return err
		}
	}
	if err := validateWriterComparison(comparison); err != nil {
		return err
	}
	entries := map[string]providers.ProviderEntry{}
	for i := range comparison.Providers {
		definition := comparison.Providers[i]
		entries[definition.ID] = providers.ProviderEntry{Definition: &definition, Revision: 1}
	}
	// Construction is local and fails before the ledger opens for missing
	// credentials, incompatible effort or invalid endpoints.
	config.TextProvider, config.TextModel, config.SpeechProvider, config.SpeechModel = "preview", "", "none", ""
	state := providers.InitialModelState(providers.Preview{}.Info(), providers.DisabledSpeech{}.Info())
	settings := providers.ModelSettings{Revision: 1, Text: state.Text, Speech: state.Speech}
	preflight, err := providers.NewRuntimeWithEntries(nil, config, client, nil, nil, settings, state, entries)
	if err != nil {
		return err
	}
	for _, candidate := range comparison.Writers {
		pair, err := preflight.PrepareRoles(state.Text, state.Speech, writerRoles(candidate.Settings, comparison.Reviewer))
		if err != nil {
			return fmt.Errorf("writer %s: %w", candidate.ID, err)
		}
		for _, role := range []domain.AIRole{domain.RoleWriter, domain.RoleReviewer} {
			provider := pair.TextProviderFor(role)
			if provider.Info().Mode != "generated" {
				return fmt.Errorf("generated writer and reviewer required")
			}
			if !providers.UsageTrackingAvailable(provider) {
				return fmt.Errorf("provider lacks attempt accounting")
			}
			if !providers.AdmissionAvailable(provider) {
				return fmt.Errorf("provider lacks pre-dispatch admission")
			}
		}
	}
	if !*dry {
		if writerComparisonNeedsCatalog(comparison) {
			// Explicit compatible effort requires the same authoritative
			// metadata allowlist as an administrator model-settings save.
			preflight.RefreshCatalog(ctx, true)
		}
		for _, candidate := range comparison.Writers {
			if err := preflight.ValidateRoleEfforts(state.Text, writerRoles(candidate.Settings, comparison.Reviewer)); err != nil {
				return fmt.Errorf("writer %s: %w", candidate.ID, err)
			}
		}
	}
	if err := os.MkdirAll(*out, 0700); err != nil {
		return err
	}
	for _, name := range []string{"report.md", "report.json", "usage.sqlite", "transcripts.jsonl"} {
		if _, err := os.Stat(filepath.Join(*out, name)); err == nil {
			return fmt.Errorf("output already exists; choose a new directory")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	ledgerPath := filepath.Join(*out, "usage.sqlite")
	file, err := os.OpenFile(ledgerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	db, err := store.Open(ledgerPath)
	if err != nil {
		return err
	}
	defer db.Close()
	at := time.Now().UTC()
	channel := domain.DefaultChannel()
	channel.ID, channel.Name = "writer-eval", "Writer comparison"
	if _, err := db.EnsureChannel(ctx, channel); err != nil {
		return err
	}
	if len(pricing.Rates) > 0 {
		current, err := db.PricingSettings(ctx)
		if err != nil {
			return err
		}
		current.Rates = pricing.Rates
		if _, err := db.SavePricing(ctx, current, current.Version); err != nil {
			return err
		}
	}
	limits := &usage.ProductionLimits{PeriodStart: at.Add(-time.Second), PeriodEnd: at.Add(24 * time.Hour), BudgetMicroUSD: budget, ConcurrentAttempts: 1, ConcurrentJobs: 1, Payers: []usage.PayerAllowance{{PayerID: "platform", BudgetMicroUSD: budget, ConcurrentAttempts: 1, ConcurrentJobs: 1}}}
	if _, err := db.SaveProductionPolicy(ctx, usage.ProductionPolicy{Limits: limits}, 1); err != nil {
		return err
	}
	gate := &usage.Gate{Repository: db}
	runtime, err := providers.NewRuntimeWithEntries(nil, config, client, db, gate, settings, state, entries)
	if err != nil {
		return err
	}
	reportedCandidates := make([]writerCandidate, 0, len(comparison.Writers))
	for _, candidate := range comparison.Writers {
		reportedCandidates = append(reportedCandidates, writerCandidate{ID: candidate.ID, Settings: reportedRoleSettings(candidate.Settings), Policy: candidate.policy()})
	}
	report := writerReport{Version: 1, DryRun: *dry, At: at, InputsSHA256: storyjudgeeval.Digest(data), ComparisonSHA256: storyjudgeeval.Digest(comparisonData), Reviewer: reportedRoleSettings(comparison.Reviewer), Candidates: reportedCandidates, Observations: []writerObservation{}}
	if *dry {
		report.FixturesSHA256 = storyjudgeeval.Digest(fixtureData)
	}
	var transcriptFile *os.File
	var transcriptEncoder *json.Encoder
	if *transcripts {
		transcriptFile, err = os.OpenFile(filepath.Join(*out, "transcripts.jsonl"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		defer transcriptFile.Close()
		transcriptEncoder = json.NewEncoder(transcriptFile)
	}
	failures := 0
	for _, candidate := range comparison.Writers {
		pair, err := runtime.PrepareRoles(state.Text, state.Speech, writerRoles(candidate.Settings, comparison.Reviewer))
		if err != nil {
			return err
		}
		runtime.Publish(1, pair, nil)
		producer := &editorial.Producer{Models: runtime}
		for _, item := range inputs.Inputs {
			if err := ctx.Err(); err != nil {
				break
			}
			started := time.Now()
			spec, specErr := writerPolicySpec(candidate, item.Spec)
			frozen, _ := json.Marshal(spec)
			observation := writerObservation{Variant: candidate.ID, Policy: candidate.policy(), InputID: item.ID, SpecSHA256: storyjudgeeval.Digest(frozen), MaxWords: spec.MaxWords, VisibleOutputTokens: spec.VisibleOutputTokens}
			if metadata, err := editorial.DialoguePlan(spec); err == nil {
				observation.Evidence, observation.Weight, observation.LongForm, observation.ShortlistSize = metadata.Evidence, metadata.Weight, metadata.LongForm, metadata.ShortlistSize
			}
			call, cancel := context.WithTimeout(usage.WithScope(ctx, channel.ID, candidate.ID+"/"+item.ID, "writer"), *timeout)
			var dialogue providers.Dialogue
			err := specErr
			if skipReason := writerSkipReason(err); skipReason != "" {
				observation.Skipped, observation.SkipReason = true, skipReason
			} else if err == nil {
				var job context.Context
				var release func()
				job, release, err = gate.BeginJob(call)
				if err == nil {
					dialogue, _, err = producer.ComposeStoredDialogue(runtime.Pin(job), spec)
					observation.Words = spokenWords(dialogue.Turns)
					observation.EstimatedSeconds = int(math.Ceil(float64(observation.Words) / 2.5))
					observation.WritingPolicy = spec.WritingEvidenceVersion
					observation.Format = dialogue.Format
					observation.FormatReasonPresent = strings.TrimSpace(dialogue.FormatReason) != ""
					observation.Turns = len(dialogue.Turns)
					release()
				}
			}
			cancel()
			observation.LatencyMS = time.Since(started).Milliseconds()
			observation.Passed = err == nil && !observation.Skipped
			if err != nil && !observation.Skipped {
				observation.Error = writerFailureCode(err)
				failures++
			}
			report.Observations = append(report.Observations, observation)
			if transcriptEncoder != nil {
				if err := transcriptEncoder.Encode(writerTranscript{Variant: observation.Variant, Policy: observation.Policy, InputID: observation.InputID, SpecSHA256: observation.SpecSHA256, Passed: observation.Passed, Error: observation.Error, Skipped: observation.Skipped, SkipReason: observation.SkipReason, Words: observation.Words, Dialogue: dialogue}); err != nil {
					return fmt.Errorf("write private transcripts: %w", err)
				}
			}
		}
	}
	if transcriptFile != nil {
		if err := transcriptFile.Close(); err != nil {
			return fmt.Errorf("close private transcripts: %w", err)
		}
		raw, err := os.ReadFile(transcriptFile.Name())
		if err != nil {
			return err
		}
		report.TranscriptsSHA256 = storyjudgeeval.Digest(raw)
	}
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	report.Ledger, err = db.UsageEvents(read, time.Time{}, "")
	if err != nil {
		return err
	}
	if db.UsageFailures() > 0 {
		return fmt.Errorf("usage recording failed; inspect isolated ledger")
	}
	report.summarize()
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	for _, item := range []struct {
		name string
		data []byte
	}{{"report.json", append(raw, '\n')}, {"report.md", []byte(report.markdown())}} {
		if err := os.WriteFile(filepath.Join(*out, item.name), item.data, 0600); err != nil {
			return err
		}
	}
	fmt.Fprint(output, report.markdown())
	if err := ctx.Err(); err != nil {
		return err
	}
	if failures > 0 {
		return fmt.Errorf("writer comparison completed with %d failed pipelines; inspect redacted report and isolated ledger", failures)
	}
	return nil
}

var errUnsupportedWriterPolicy = errors.New("unsupported writing policy")

func writerPolicySpec(candidate writerCandidate, spec editorial.DialogueSpec) (editorial.DialogueSpec, error) {
	if candidate.policy() == "current" {
		current, err := editorial.CurrentDialogueSpec(spec)
		if err != nil {
			return spec, err
		}
		return current, nil
	}
	if !spec.SupportsWritingPolicy() {
		return spec, errUnsupportedWriterPolicy
	}
	return spec, nil
}

func writerSkipReason(err error) string {
	switch {
	case errors.Is(err, editorial.ErrUnsupportedDialogueInput):
		return "unsupported_dialogue_input"
	case errors.Is(err, errUnsupportedWriterPolicy):
		return "unsupported_writing_policy"
	default:
		return ""
	}
}

func writerRoles(writer, reviewer domain.RoleModelSettings) map[domain.AIRole]domain.RoleModelSettings {
	return map[domain.AIRole]domain.RoleModelSettings{domain.RoleWriter: writer, domain.RoleReviewer: reviewer}
}

func writerComparisonNeedsCatalog(comparison writerComparison) bool {
	apiTypes := map[string]string{"openai-compatible": "openai-compatible"}
	for _, definition := range comparison.Providers {
		apiTypes[definition.ID] = definition.APIType
	}
	roles := []domain.RoleModelSettings{comparison.Reviewer}
	for _, candidate := range comparison.Writers {
		roles = append(roles, candidate.Settings)
	}
	for _, role := range roles {
		if role.Model != nil && apiTypes[role.Model.Provider] == "openai-compatible" && role.Effort != "" && role.Effort != "default" {
			return true
		}
	}
	return false
}

func reportedRoleSettings(settings domain.RoleModelSettings) domain.RoleModelSettings {
	settings.AdditionalInstructions = ""
	return settings
}
func spokenWords(turns []domain.Turn) int {
	count := 0
	for _, turn := range turns {
		count += len(strings.Fields(turn.Text))
	}
	return count
}
func writerFailureCode(err error) string {
	// Error strings can include source/report IDs or adapter response excerpts.
	// Reports retain fixed diagnostic classes, never uncontrolled error bodies.
	switch {
	case errors.Is(err, editorial.ErrReviewRejected):
		return "review_rejected"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, providers.ErrUnavailable):
		return "provider_unavailable"
	default:
		var rejection providers.Rejection
		if errors.As(err, &rejection) {
			return "invalid_draft_or_provider_refusal"
		}
		return "provider_or_admission_failure"
	}
}
