// Command story-judge-eval evaluates frozen stories without opening application
// data or changing the station's selected production settings.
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
	"unicode/utf8"

	"github.com/AntSan813/rill/internal/domain"
	"github.com/AntSan813/rill/internal/editorial"
	"github.com/AntSan813/rill/internal/providers"
	"github.com/AntSan813/rill/internal/research/storyjudgeeval"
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

func loadPricing(path string) (usage.PricingSettings, error) {
	var pricing usage.PricingSettings
	if path == "" {
		return pricing, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return pricing, err
	}
	if err := json.Unmarshal(data, &pricing); err != nil {
		return pricing, err
	}
	if pricing.Version == 0 {
		var envelope struct {
			Settings usage.PricingSettings `json:"settings"`
		}
		if err := json.Unmarshal(data, &envelope); err != nil {
			return pricing, err
		}
		pricing = envelope.Settings
	}
	if pricing.Version < 1 {
		return pricing, fmt.Errorf("pricing requires versioned PricingSettings")
	}
	seen := map[string]bool{}
	for _, rate := range pricing.Rates {
		if !rate.Valid() || seen[rate.Key()] {
			return pricing, fmt.Errorf("pricing has invalid or duplicate rates")
		}
		seen[rate.Key()] = true
	}
	return pricing, nil
}

type providerFactory func(providers.Config, *http.Client) (providers.TextProvider, error)

func productionProvider(config providers.Config, client *http.Client) (providers.TextProvider, error) {
	config.SpeechProvider, config.SpeechModel = "none", ""
	text, _, err := providers.NewRegistry().Build(config, client)
	return text, err
}

func run(ctx context.Context, args []string, output io.Writer) error {
	mode, remaining, err := evaluationMode(args)
	if err != nil {
		return err
	}
	if mode == "writer" {
		return runWriter(ctx, remaining, output)
	}
	if mode == "judge-compare" {
		return runJudgeCompare(remaining, output)
	}
	return runWithProvider(ctx, remaining, output, productionProvider)
}

func evaluationMode(args []string) (string, []string, error) {
	mode, remaining := "judge", []string{}
	seen := false
	for i := 0; i < len(args); i++ {
		value := ""
		if args[i] == "-mode" || args[i] == "--mode" {
			if i+1 >= len(args) {
				return "", nil, fmt.Errorf("mode requires judge, judge-compare or writer")
			}
			i++
			value = args[i]
		} else if strings.HasPrefix(args[i], "-mode=") || strings.HasPrefix(args[i], "--mode=") {
			_, value, _ = strings.Cut(args[i], "=")
		} else {
			remaining = append(remaining, args[i])
			continue
		}
		if seen || value != "judge" && value != "judge-compare" && value != "writer" {
			return "", nil, fmt.Errorf("mode must be selected once as judge, judge-compare or writer")
		}
		seen, mode = true, value
	}
	return mode, remaining, nil
}

func runWithProvider(ctx context.Context, args []string, output io.Writer, build providerFactory) error {
	flags := flag.NewFlagSet("story-judge-eval", flag.ContinueOnError)
	flags.SetOutput(output)
	flags.String("mode", "judge", "judge, judge-compare or writer; use -mode <mode> -help for mode-specific flags")
	storiesPath := flags.String("stories", "", "frozen stories JSON; optional reports include excerpts and permitted article_text")
	ratingsPath := flags.String("ratings", "", "optional JSON object mapping story IDs to skip, mention, segment or deep")
	brief := flags.String("brief", "", "station brief, up to 1000 characters")
	stationPath := flags.String("station", "", "optional frozen domain.Channel JSON; replaces -brief")
	out := flags.String("out", "", "new output directory for report.md, answers.json and isolated usage.sqlite")
	dry := flags.Bool("dry-run", false, "use synthetic fixture judgments with no network or keys")
	fixturesPath := flags.String("fixtures", "", "optional JSON object mapping story IDs to synthetic judgments; requires dry-run")
	pricingPath := flags.String("pricing", "", "optional PricingSettings JSON or Costs API response")
	budgetUSD := flags.String("budget-usd", "", "explicit estimated-dollar allowance for this isolated live evaluation")
	timeout := flags.Duration("timeout", 60*time.Second, "deadline per complete judge call, up to five minutes")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *storiesPath == "" || *out == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: story-judge-eval -stories file.json [-station station.json | -brief 'station brief'] -out directory [-ratings ratings.json] [-dry-run | -budget-usd amount]")
	}
	if *stationPath == "" && utf8.RuneCountInString(*brief) > 1000 || *timeout <= 0 || *timeout > 5*time.Minute {
		return fmt.Errorf("choose a brief of at most 1000 characters and timeout up to five minutes")
	}
	if !*dry && *fixturesPath != "" {
		return fmt.Errorf("fixtures requires dry-run")
	}
	channel := domain.DefaultChannel()
	channel.ID, channel.Name, channel.Brief = "story-judge-eval", "Story judge evaluation", *brief
	var stationData []byte
	if *stationPath != "" {
		var err error
		stationData, err = os.ReadFile(*stationPath)
		if err != nil {
			return fmt.Errorf("station: %w", err)
		}
		var station *storyjudgeeval.Station
		if err := json.Unmarshal(stationData, &station); err != nil {
			return fmt.Errorf("station: %w", err)
		}
		if station == nil {
			return fmt.Errorf("station requires a Channel JSON object")
		}
		channel = domain.Channel(*station)
		if strings.TrimSpace(channel.ID) == "" {
			channel.ID = "story-judge-eval"
		}
		if channel.ProducerBrief != nil {
			if err := channel.ProducerBrief.Validate(); err != nil {
				return fmt.Errorf("station producer_brief: %w", err)
			}
			brief := domain.NextProducerBrief(channel, *channel.ProducerBrief)
			channel.ProducerBrief = &brief
		}
	}
	data, err := os.ReadFile(*storiesPath)
	if err != nil {
		return err
	}
	stories, err := storyjudgeeval.LoadStories(data)
	if err != nil {
		return fmt.Errorf("stories: %w", err)
	}
	ratings := map[string]string{}
	var ratingsData []byte
	if *ratingsPath != "" {
		ratingsData, err = os.ReadFile(*ratingsPath)
		if err != nil {
			return err
		}
		ratings, err = storyjudgeeval.LoadRatings(ratingsData, stories)
		if err != nil {
			return fmt.Errorf("ratings: %w", err)
		}
	}
	pricing, err := loadPricing(*pricingPath)
	if err != nil {
		return err
	}
	config := providers.ConfigFromEnv()
	var budget *usage.MicroUSD
	var client *http.Client
	var fixturesData []byte
	if *dry {
		config = storyjudgeeval.FixtureConfig()
		value := usage.MicroUSD(10_000_000)
		budget = &value
		fixturesData = storyjudgeeval.DefaultFixtures(stories)
		if *fixturesPath != "" {
			fixturesData, err = os.ReadFile(*fixturesPath)
			if err != nil {
				return err
			}
		}
		client, err = storyjudgeeval.FixtureClient(fixturesData, stories)
		if err != nil {
			return fmt.Errorf("fixtures: %w", err)
		}
		rate := storyjudgeeval.FixtureRate()
		priced := false
		for _, existing := range pricing.Rates {
			priced = priced || existing.Key() == rate.Key()
		}
		if !priced {
			pricing.Rates = append(pricing.Rates, rate)
		}
	} else {
		budget, err = budgetDollars(*budgetUSD)
		if err != nil {
			return err
		}
	}
	provider, err := build(config, client)
	if err != nil {
		return err
	}
	if provider.Info().Mode != "generated" || strings.TrimSpace(provider.Info().Model) == "" {
		return fmt.Errorf("a generated production text provider is required; use dry-run for synthetic fixtures")
	}
	if _, ok := provider.(providers.UsageReporter); !ok {
		return fmt.Errorf("this text provider has no provider-attempt usage tracking")
	}
	if _, ok := provider.(providers.AdmissionReporter); !ok {
		return fmt.Errorf("this text provider has no pre-dispatch admission support")
	}
	if err := os.MkdirAll(*out, 0700); err != nil {
		return err
	}
	for _, name := range []string{"report.md", "answers.json", "usage.sqlite"} {
		if _, err := os.Stat(filepath.Join(*out, name)); err == nil {
			return fmt.Errorf("output already exists; choose a new directory")
		} else if !os.IsNotExist(err) {
			return err
		}
	}
	ledgerPath := filepath.Join(*out, "usage.sqlite")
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
	at := time.Now().UTC()
	// The isolated evaluation funds every attempt itself. Keep the exported
	// owner on the frozen input and report, separate from ledger funding.
	fundingStation := channel
	fundingStation.OwnerID = "system"
	if _, err := db.EnsureChannel(ctx, fundingStation); err != nil {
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
	providers.RecordUsage(provider, db)
	if err := providers.ConfigureAdmission(provider, gate); err != nil {
		return err
	}
	requests := storyjudgeeval.Requests(channel, stories)
	questions, err := json.Marshal(requests)
	if err != nil {
		return err
	}
	station := storyjudgeeval.Station(channel)
	report := storyjudgeeval.Report{Version: 1, DryRun: *dry, At: at, Brief: channel.Brief, Station: &station, JudgeAirtime: storyjudgeeval.RequestAirtime(requests[0]), PromptVersion: editorial.StoryJudgePromptVersion, Prompt: requests[0].Instructions, Provider: provider.Info(), StoriesSHA256: storyjudgeeval.Digest(data), RequestsSHA256: storyjudgeeval.Digest(questions), Stories: stories, Ratings: ratings}
	if stationData != nil {
		report.StationSHA256 = storyjudgeeval.Digest(stationData)
	}
	if ratingsData != nil {
		report.RatingsSHA256 = storyjudgeeval.Digest(ratingsData)
	}
	if *dry {
		report.FixturesSHA256 = storyjudgeeval.Digest(fixturesData)
	}
	job, release, err := gate.BeginJob(usage.WithScope(ctx, channel.ID, "", "story_judge"))
	if err != nil {
		for _, story := range stories {
			report.Observations = append(report.Observations, storyjudgeeval.Observation{ID: story.ID, Model: provider.Info().Model, Error: err.Error()})
		}
	} else {
		report.Observations = storyjudgeeval.Run(job, provider, channel, stories, *timeout)
		release()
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
	report.Statistics = storyjudgeeval.Summarize(report.Observations, ratings, report.Ledger)
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	for _, file := range []struct {
		name string
		data []byte
	}{{"answers.json", append(raw, '\n')}, {"report.md", []byte(report.Markdown())}} {
		if err := os.WriteFile(filepath.Join(*out, file.name), file.data, 0600); err != nil {
			return err
		}
	}
	fmt.Fprint(output, report.Markdown())
	fmt.Fprintf(output, "\nWrote %s and the isolated usage ledger\n", filepath.Join(*out, "report.md"))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if report.Statistics.Failed > 0 {
		return fmt.Errorf("evaluation contains %d failed calls; inspect report.md and answers.json", report.Statistics.Failed)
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
