// Command baseline reads a frozen research fixture and emits current-curation
// diagnostics. It never opens application data, loads .env, or calls providers.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/AntSan813/rill/internal/research/baseline"
)

func run(args []string, output io.Writer) error {
	flags := flag.NewFlagSet("baseline", flag.ContinueOnError)
	fixturePath := flags.String("fixture", "", "frozen timeline JSON")
	root := flags.String("repo", ".", "checkout root used for source provenance")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *fixturePath == "" || flags.NArg() != 0 {
		return fmt.Errorf("usage: baseline -fixture testdata/research/synthetic.json [-repo .]")
	}
	data, err := os.ReadFile(*fixturePath)
	if err != nil {
		return err
	}
	fixture, err := baseline.Load(data)
	if err != nil {
		return fmt.Errorf("fixture: %w", err)
	}
	code, err := baseline.CodeProvenance(*root)
	if err != nil {
		return err
	}
	result, err := baseline.Replay(fixture, baseline.SHA256(data), code)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	return encoder.Encode(result)
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
