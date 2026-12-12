package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestOperatorProcessHelper(t *testing.T) {
	if os.Getenv("RILL_OPERATOR_TEST_PROCESS") != "1" {
		return
	}
	os.Args = append([]string{"finalfm"}, strings.Split(os.Getenv("RILL_OPERATOR_TEST_ARGS"), "\n")...)
	main()
}

func TestOperatorConfiguredListenerAndShutdown(t *testing.T) {
	if _, err := os.Stat("/proc/self/fd"); err != nil {
		t.Skip("Linux socket transport")
	}
	group, err := user.LookupGroupId(strconv.Itoa(os.Getgid()))
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(".", ".operator-process-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	dir, err = filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "operator.sock")
	data := t.TempDir()
	log, err := os.Create(filepath.Join(data, "process.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	args := []string{"-env=", "-addr=127.0.0.1:0", "-data=" + data, "-web=", "-production", "-access-mode=invited", "-public-origin=https://operator-fixture.invalid", "-refresh-interval=0", "-operator-group=" + group.Name, "-operator-socket=" + socket}
	cmd := exec.Command(os.Args[0], "-test.run=^TestOperatorProcessHelper$")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.Getenv("TMPDIR"), "FINALFM_TEXT_PROVIDER=preview", "FINALFM_SPEECH_PROVIDER=none", "RILL_OPERATOR_TEST_PROCESS=1", "RILL_OPERATOR_TEST_ARGS=" + strings.Join(args, "\n")}
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer func() { cmd.Process.Kill() }()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: time.Second}
	deadline := time.Now().Add(10 * time.Second)
	for {
		response, err := client.Get("http://operator/v1/channels")
		if err == nil {
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode != 200 || !strings.Contains(string(body), "ai-tech") {
				t.Fatalf("configured listener lacks operator authority: %d %s", response.StatusCode, body)
			}
			break
		}
		select {
		case err := <-done:
			t.Fatal("server exited before becoming ready", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("configured socket never became ready", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("server failed shutdown", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("socket server shutdown did not complete")
	}
	if _, err := os.Lstat(socket); !os.IsNotExist(err) {
		t.Fatal("configured socket survived shutdown", err)
	}
}
