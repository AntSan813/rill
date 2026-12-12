// finalfm-access performs explicit local operator account actions. It does not
// call providers, send invitations, read .env or start the application worker.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/AntSan813/rill/internal/auth"
	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func main() {
	dataDir := flag.String("data", "data", "SQLite directory for an explicit operator account action")
	create := flag.String("create-account", "", "create an invited account with this public handle")
	role := flag.String("role", "listener", "new account role: listener or admin")
	legacy := flag.String("legacy-listener", "", "explicitly map a verified existing local listener ID; never inferred")
	verified := flag.Bool("legacy-link-verified", false, "operator confirms the legacy identity/ownership mapping was verified")
	issue := flag.String("issue-code", "", "issue one single-use sign-in code for this account ID")
	ttl := flag.Duration("code-ttl", auth.DefaultCodeTTL, "sign-in code lifetime, 1 minute–24 hours")
	revoke := flag.String("revoke-account", "", "revoke an account and all its sessions/codes")
	markTest := flag.String("mark-test-traffic", "", "mark this account's future listening sessions as test traffic")
	testTraffic := flag.Bool("test-traffic", true, "test-traffic value for -mark-test-traffic; existing session provenance remains unchanged")
	productionStatus := flag.Bool("production-status", false, "read persisted production policy, estimated spend and attempt totals")
	productionPolicy := flag.String("production-policy", "", "save usage limits from a ProductionPolicy JSON file; requires current version")
	stopProduction := flag.Bool("stop-production", false, "persist a stop for all new provider attempts")
	resumeProduction := flag.Bool("resume-production", false, "resume using existing explicit dollar budgets; never refills them")
	flag.Parse()
	operations := 0
	for _, operation := range []bool{*create != "", *issue != "", *revoke != "", *markTest != "", *productionStatus, *productionPolicy != "", *stopProduction, *resumeProduction} {
		if operation {
			operations++
		}
	}
	if operations != 1 || flag.NArg() != 0 {
		fail("choose exactly one account action (including -mark-test-traffic) or production action (-production-status, -production-policy, -stop-production, -resume-production)")
	}
	if *legacy != "" && (*create == "" || !*verified) || *verified && *legacy == "" {
		fail("a legacy mapping requires -create-account, -legacy-listener and -legacy-link-verified after verifying ownership; no history is claimed automatically")
	}
	var edited usage.ProductionPolicy
	if *productionPolicy != "" {
		raw, err := os.ReadFile(*productionPolicy)
		if err != nil {
			fail("read production policy: " + err.Error())
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&edited); err != nil || edited.Version < 1 || !edited.Configured() {
			fail("production policy needs the current version, valid usage limits and concurrency settings")
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			fail("send exactly one production policy JSON object")
		}
	}
	db, err := store.Open(filepath.Join(*dataDir, "finalfm.sqlite"))
	if err != nil {
		fail("open account database: " + err.Error())
	}
	defer db.Close()
	service := &auth.Service{Repository: db}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var result any
	if *create != "" {
		result, err = service.CreateAccount(ctx, *create, *role, *legacy)
	} else if *issue != "" {
		var code string
		var expires time.Time
		code, expires, err = service.IssueCode(ctx, *issue, *ttl)
		result = map[string]any{"account_id": *issue, "code": code, "expires_at": expires}
	} else if *revoke != "" {
		err = db.RevokeAccount(ctx, *revoke, time.Now().UTC())
		result = map[string]string{"account_id": *revoke, "status": "revoked"}
	} else if *markTest != "" {
		err = db.SetAccountTestTraffic(ctx, *markTest, *testTraffic)
		result = map[string]any{"account_id": *markTest, "test_traffic": *testTraffic, "scope": "future_session_registration"}
	} else if *productionStatus {
		result, err = db.ProductionReport(ctx)
	} else if *productionPolicy != "" {
		result, err = db.SaveProductionPolicy(ctx, edited, edited.Version)
	} else {
		var policy usage.ProductionPolicy
		policy, err = db.ProductionPolicy(ctx)
		if err == nil {
			if *resumeProduction && !policy.Configured() {
				fail("configure usage limits before resuming AI work")
			}
			policy.Stopped = *stopProduction
			result, err = db.SaveProductionPolicy(ctx, policy, policy.Version)
		}
	}
	if err != nil {
		fail("operator operation: " + err.Error())
	}
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		fail("write operator result: " + err.Error())
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(1)
}
