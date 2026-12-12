// Command decision-eval measures frozen reporting decisions in an isolated
// usage ledger. It never opens application data or changes production models.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/AntSan813/rill/internal/decisions"
	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/research/decisioneval"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func budgetDollars(value string) (*usage.MicroUSD, error) {
	amount, ok := new(big.Rat).SetString(value)
	if !ok || len(value) > 32 || amount.Sign() <= 0 {
		return nil, fmt.Errorf("budget-usd requires a positive dollar amount")
	}
	amount.Mul(amount, big.NewRat(1_000_000, 1))
	if !amount.IsInt() || !amount.Num().IsInt64() || amount.Num().Int64() > int64(usage.MaxMicroUSD) {
		return nil, fmt.Errorf("budget-usd supports at most six decimal places within the allowance limit")
	}
	result := usage.MicroUSD(amount.Num().Int64())
	return &result, nil
}

func run(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("decision-eval", flag.ContinueOnError)
	flags.SetOutput(output)
	datasetPath := flags.String("dataset", "", "frozen stories and headline pairs JSON")
	labelsPath := flags.String("labels", "", "Markdown note with human checkbox labels")
	outPath := flags.String("out", "", "output directory for report.md, answers.json and usage.sqlite")
	modelNames := flags.String("models", "jev,luna,haiku", "comma-separated model names, or selected to use DECISION_MODEL")
	dry := flags.Bool("dry-run", false, "use recorded synthetic responses without a key or network")
	fixturesPath := flags.String("fixtures", "", "optional recorded responses JSON for dry-run")
	pricingPath := flags.String("pricing", "", "optional PricingSettings JSON or Costs API response")
	budgetUSD := flags.String("budget-usd", "", "explicit dollar allowance for this isolated live comparison")
	threshold := flags.Float64("confidence", 0.8, "confidence threshold from 0 to 1")
	asOf := flags.String("as-of", "", "reporting assessment time (RFC3339; default current UTC)")
	timeout := flags.Duration("timeout", 60*time.Second, "deadline per complete decision call")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *datasetPath == "" || *labelsPath == "" || *outPath == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: decision-eval -dataset file.json -labels note.md -out directory [-dry-run | -budget-usd amount]")
	}
	if !decisions.UnitInterval(*threshold) || *timeout <= 0 || *timeout > 5*time.Minute {
		return fmt.Errorf("choose confidence from 0 to 1 and timeout up to five minutes")
	}
	if !*dry && *fixturesPath != "" {
		return fmt.Errorf("fixtures requires dry-run")
	}
	at := time.Now().UTC()
	assessment := at
	if *asOf != "" {
		var err error
		assessment, err = time.Parse(time.RFC3339, *asOf)
		if err != nil {
			return fmt.Errorf("as-of: %w", err)
		}
	}
	data, err := os.ReadFile(*datasetPath)
	if err != nil {
		return err
	}
	dataset, err := decisioneval.LoadDataset(data)
	if err != nil {
		return fmt.Errorf("dataset: %w", err)
	}
	labelData, err := os.ReadFile(*labelsPath)
	if err != nil {
		return err
	}
	labels, err := decisioneval.ParseLabels(labelData)
	if err != nil {
		return err
	}
	if err := decisioneval.ValidateLabels(dataset, labels); err != nil {
		return err
	}
	config := providers.DecisionConfigFromEnv()
	names := strings.Split(*modelNames, ",")
	if *modelNames == "selected" {
		names = []string{config.Model}
	}
	models, seen := []string{}, map[string]bool{}
	for _, name := range names {
		model, err := providers.DecisionModel(name)
		if err != nil {
			return err
		}
		if seen[model] {
			return fmt.Errorf("model names must be distinct")
		}
		seen[model], models = true, append(models, model)
	}
	var budget *usage.MicroUSD
	if *dry {
		fixtureBudget := usage.MicroUSD(10_000_000)
		budget = &fixtureBudget
	} else {
		if strings.TrimSpace(config.Key) == "" {
			return fmt.Errorf("FINALFM_PROVIDER_KEY_OPENROUTER is required (OPENROUTER_API_KEY is a deprecated fallback); use dry-run for fixtures")
		}
		budget, err = budgetDollars(*budgetUSD)
		if err != nil {
			return err
		}
	}
	var client *http.Client
	fixtureData := []byte(nil)
	if *dry {
		fixtureData = decisioneval.FixtureAnswers
		if *fixturesPath != "" {
			fixtureData, err = os.ReadFile(*fixturesPath)
			if err != nil {
				return err
			}
		}
		client, err = decisioneval.FixtureClient(fixtureData)
		if err != nil {
			return fmt.Errorf("fixtures: %w", err)
		}
		config.Key = "synthetic-fixture"
	}
	var pricing usage.PricingSettings
	if *pricingPath != "" {
		pricingData, err := os.ReadFile(*pricingPath)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(pricingData, &pricing); err != nil {
			return err
		}
		if pricing.Version == 0 {
			var envelope struct {
				Settings usage.PricingSettings `json:"settings"`
			}
			if err := json.Unmarshal(pricingData, &envelope); err != nil {
				return err
			}
			pricing = envelope.Settings
		}
		if pricing.Version < 1 {
			return fmt.Errorf("pricing requires versioned PricingSettings")
		}
		seenRates := map[string]bool{}
		for _, rate := range pricing.Rates {
			if !rate.Valid() || seenRates[rate.Key()] {
				return fmt.Errorf("pricing has invalid or duplicate rates")
			}
			seenRates[rate.Key()] = true
		}
	}
	if err := os.MkdirAll(*outPath, 0700); err != nil {
		return err
	}
	for _, name := range []string{"report.md", "answers.json", "usage.sqlite"} {
		if _, err := os.Stat(filepath.Join(*outPath, name)); err == nil {
			return fmt.Errorf("output already exists; choose a new directory")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	ledgerPath := filepath.Join(*outPath, "usage.sqlite")
	f, err := os.OpenFile(ledgerPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	db, err := store.Open(ledgerPath)
	if err != nil {
		return err
	}
	defer db.Close()
	channel, err := db.EnsureChannel(ctx, domain.DefaultChannel())
	if err != nil {
		return err
	}
	if err := db.EnsureCatalog(ctx, nil, 2, at); err != nil {
		return err
	}
	topics, err := db.Topics(ctx)
	if err != nil {
		return err
	}
	if *pricingPath != "" {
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
	cases := decisioneval.Cases(dataset, topics, assessment)
	for _, item := range cases {
		if err := item.Request.Validate(); err != nil {
			return err
		}
	}
	questions, err := json.Marshal(cases)
	if err != nil {
		return err
	}
	report := decisioneval.Report{Version: 1, DryRun: *dry, At: at, AsOf: assessment, DatasetSHA256: decisioneval.Digest(data), LabelsSHA256: decisioneval.Digest(labelData), QuestionsSHA256: decisioneval.Digest(questions), Threshold: *threshold, Cases: cases, Labels: labels, Observations: decisioneval.Rules(dataset, topics)}
	if *dry {
		report.FixtureSHA256 = decisioneval.Digest(fixtureData)
	}
	failures := 0
	for _, model := range models {
		config.Model = model
		provider, err := providers.NewDecisionProvider(config, client)
		if err != nil {
			return err
		}
		if err := providers.ConfigureAdmission(provider, gate); err != nil {
			return err
		}
		job, release, err := gate.BeginJob(usage.WithScope(ctx, channel.ID, "", ""))
		results := []decisioneval.Observation{}
		if err != nil {
			for _, item := range cases {
				results = append(results, decisioneval.Observation{Model: model, Key: item.Key, Task: item.Task, Stage: item.Request.Stage, Error: err.Error()})
			}
		} else {
			results = decisioneval.Run(job, provider, channel.ID, cases, *timeout)
			release()
		}
		for _, observation := range results {
			if observation.Error != "" {
				failures++
			}
		}
		report.Observations = append(report.Observations, results...)
		fmt.Fprintf(output, "%s: %d decisions assessed\n", model, len(results))
	}
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	report.Ledger, err = db.UsageEvents(read, time.Time{}, "")
	if err != nil {
		return err
	}
	if db.UsageFailures() > 0 {
		return fmt.Errorf("usage recording failed; review the isolated ledger before comparing costs")
	}
	report.Statistics = decisioneval.Summarize(report.Observations, labels, report.Ledger, *threshold)
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{{"answers.json", append(raw, '\n')}, {"report.md", []byte(report.Markdown())}} {
		if err := os.WriteFile(filepath.Join(*outPath, file.name), file.data, 0600); err != nil {
			return err
		}
	}
	fmt.Fprintf(output, "Wrote %s and the isolated usage ledger\n", filepath.Join(*outPath, "report.md"))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if failures > 0 {
		return fmt.Errorf("comparison contains %d failed calls; inspect report.md and answers.json", failures)
	}
	return nil
}

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
