package main

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/AntSan813/rill/internal/store"
	"github.com/AntSan813/rill/internal/usage"
)

func TestAccessCommandHelper(t *testing.T) {
	if os.Getenv("FINALFM_ACCESS_TEST_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"finalfm-access"}, os.Args[i+1:]...)
			break
		}
	}
	flag.CommandLine = flag.NewFlagSet("finalfm-access", flag.ExitOnError)
	main()
	os.Exit(0)
}

func TestWeeklyOnlyPolicyOperatorSaveAndResume(t *testing.T) {
	data := t.TempDir()
	db, err := store.Open(filepath.Join(data, "finalfm.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	policy := usage.ProductionPolicy{Version: 1, Stopped: true, Limits: &usage.ProductionLimits{ConcurrentAttempts: 1, ConcurrentJobs: 1}, Weekly: &usage.WeeklyLimits{Timezone: "UTC", DefaultStationMicroUSD: 1_000_000, SharedMicroUSD: 1_000_000}}
	raw, _ := json.Marshal(policy)
	path := filepath.Join(t.TempDir(), "weekly.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(exe, append([]string{"-test.run=TestAccessCommandHelper", "--", "-data", data}, args...)...)
		cmd.Env = append(os.Environ(), "FINALFM_ACCESS_TEST_HELPER=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("operator %v: %v %s", args, err, out)
		}
	}
	run("-production-policy", path)
	run("-resume-production")
	run("-production-status")
	db, err = store.Open(filepath.Join(data, "finalfm.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	saved, err := db.ProductionPolicy(context.Background())
	if err != nil || saved.Stopped || saved.Weekly == nil || saved.Version != 3 {
		t.Fatal("operator failed to save and resume weekly policy", saved, err)
	}
}
