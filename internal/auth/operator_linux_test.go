package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
)

func TestOperatorIndependentSlotsAndStableClientSymlink(t *testing.T) {
	bluePath := operatorPath(t)
	greenPath := filepath.Join(filepath.Dir(bluePath), "green.sock")
	blue, err := ListenOperator(bluePath, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	defer blue.Close()
	green, err := ListenOperator(greenPath, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	defer green.Close()
	stable := filepath.Join(filepath.Dir(bluePath), "current.sock")
	if err := os.Symlink(filepath.Base(greenPath), stable); err != nil {
		t.Fatal(err)
	}
	accepted := make(chan error, 1)
	go func() {
		conn, err := green.Accept()
		if err == nil {
			conn.Close()
		}
		accepted <- err
	}()
	conn, err := net.Dial("unix", stable)
	if err != nil {
		t.Fatal("symlink client cannot reach slot", err)
	}
	conn.Close()
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
	if other, err := ListenOperator(stable, os.Getgid()); err == nil {
		other.Close()
		t.Fatal("server bound over stable symlink")
	}
	blue.Close()
	if _, err := os.Lstat(greenPath); err != nil {
		t.Fatal("closing blue removed green", err)
	}
	if _, err := os.Lstat(stable); err != nil {
		t.Fatal("server removed promoter symlink", err)
	}
}

func TestOperatorConcurrentStartDoesNotReplaceLiveSocket(t *testing.T) {
	path := operatorPath(t)
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan net.Listener, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			listener, err := ListenOperator(path, os.Getgid())
			if err == nil {
				results <- listener
			}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	count := 0
	for listener := range results {
		count++
		defer listener.Close()
	}
	if count != 1 {
		t.Fatalf("%d processes published at one live socket path", count)
	}
}

func operatorPath(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp(".", ".operator-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	dir, err = filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "operator.sock")
}

func TestOperatorSocketPrincipalPeerAndTCPSeparation(t *testing.T) {
	path := operatorPath(t)
	listener, err := ListenOperator(path, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		principal, _ := FromContext(r.Context())
		peer, _ := OperatorPeerFromContext(r.Context())
		json.NewEncoder(w).Encode(struct {
			Principal Principal
			Peer      OperatorPeer
			Operator  bool
		}{principal, peer, IsOperator(r.Context())})
	})
	server := &http.Server{Handler: handler, ConnContext: OperatorConnContext}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport}
	response, err := client.Get("http://operator/check")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var value struct {
		Principal Principal
		Peer      OperatorPeer
		Operator  bool
	}
	if err := json.NewDecoder(response.Body).Decode(&value); err != nil {
		t.Fatal(err)
	}
	if !value.Operator || value.Principal.AccountID != OperatorID || value.Principal.ListenerID != OperatorID || value.Principal.Role != "operator" || value.Principal.Handle != "Operator (Claude)" || !value.Principal.IsAdmin() || value.Peer.UID != uint32(os.Getuid()) || value.Peer.GID != uint32(os.Getgid()) || value.Peer.PID != int32(os.Getpid()) {
		t.Fatalf("unexpected operator identity/credentials: %+v", value)
	}
	tcp := httptest.NewUnstartedServer(handler)
	tcp.Config.ConnContext = OperatorConnContext
	tcp.Start()
	defer tcp.Close()
	request, _ := http.NewRequest("GET", tcp.URL, nil)
	request.Header.Set("X-FinalFM-Admin", "true")
	request.Header.Set("X-FinalFM-Listener", OperatorID)
	request.Header.Set("Authorization", "Bearer "+OperatorID)
	response, err = tcp.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if err := json.NewDecoder(response.Body).Decode(&value); err != nil {
		t.Fatal(err)
	}
	if value.Operator || value.Principal.AccountID != "" || value.Peer.PID != 0 {
		t.Fatalf("TCP gained socket identity: %+v", value)
	}
	ctx := WithPrincipal(context.Background(), Principal{AccountID: OperatorID, ListenerID: OperatorID, Role: "operator"})
	if IsOperator(ctx) {
		t.Fatal("a role without a Unix peer gained operator authority")
	}
}

func TestOperatorSocketPermissionsStaleAndActive(t *testing.T) {
	path := operatorPath(t)
	listener, err := ListenOperator(path, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat := info.Sys().(*syscall.Stat_t)
	if info.Mode().Perm() != 0660 || stat.Uid != uint32(os.Geteuid()) || stat.Gid != uint32(os.Getgid()) {
		t.Fatalf("unsafe socket mode/owner: %v %+v", info.Mode(), stat)
	}
	if second, err := ListenOperator(path, os.Getgid()); err == nil {
		second.Close()
		t.Fatal("replaced a live socket")
	}
	listener.Close()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket survived clean close", err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	if err := os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	listener, err = ListenOperator(path, os.Getgid())
	if err != nil {
		t.Fatal("could not replace a stale owned socket", err)
	}
	listener.Close()
}

func TestOperatorSocketRefusesUnsafePaths(t *testing.T) {
	for _, scenario := range []string{"file", "symlink", "directory-symlink", "ancestor-symlink", "world-directory", "group-directory", "world-ancestor", "world-socket", "relative", "unclean", "wrong-group", "invalid-group"} {
		t.Run(scenario, func(t *testing.T) {
			path := operatorPath(t)
			gid := os.Getgid()
			switch scenario {
			case "file":
				if err := os.WriteFile(path, []byte("preserve"), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink("missing", path); err != nil {
					t.Fatal(err)
				}
			case "directory-symlink", "ancestor-symlink":
				alias := filepath.Dir(path) + "-alias"
				if err := os.Symlink(filepath.Dir(path), alias); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Remove(alias) })
				if scenario == "directory-symlink" {
					path = filepath.Join(alias, "operator.sock")
				} else {
					if err := os.Mkdir(filepath.Join(filepath.Dir(path), "inner"), 0700); err != nil {
						t.Fatal(err)
					}
					path = filepath.Join(alias, "inner", "operator.sock")
				}
			case "world-directory":
				if err := os.Chmod(filepath.Dir(path), 0777); err != nil {
					t.Fatal(err)
				}
			case "group-directory":
				if err := os.Chmod(filepath.Dir(path), 0770); err != nil {
					t.Fatal(err)
				}
			case "world-ancestor":
				if err := os.Chmod(filepath.Dir(path), 0777); err != nil {
					t.Fatal(err)
				}
				inner := filepath.Join(filepath.Dir(path), "inner")
				if err := os.Mkdir(inner, 0700); err != nil {
					t.Fatal(err)
				}
				path = filepath.Join(inner, "operator.sock")
			case "world-socket", "wrong-group":
				stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
				if err != nil {
					t.Fatal(err)
				}
				stale.SetUnlinkOnClose(false)
				stale.Close()
				mode := os.FileMode(0660)
				if scenario == "world-socket" {
					mode = 0666
				} else {
					gid++
				}
				if err := os.Chmod(path, mode); err != nil {
					t.Fatal(err)
				}
			case "relative":
				path = "operator.sock"
			case "unclean":
				path = filepath.Dir(path) + "/../" + filepath.Base(filepath.Dir(path)) + "/operator.sock"
			case "invalid-group":
				gid = -1
			}
			if listener, err := ListenOperator(path, gid); err == nil {
				listener.Close()
				t.Fatal("served insecure path")
			}
			if scenario == "file" {
				data, err := os.ReadFile(path)
				if err != nil || string(data) != "preserve" {
					t.Fatal("unsafe file removed", err)
				}
			}
		})
	}
	if os.Geteuid() != 0 && operatorDirectory("/usr/operator.sock") == nil {
		t.Fatal("accepted unexpected directory owner")
	}
}

func TestOperatorSocketClosePreservesReplacedPath(t *testing.T) {
	path := operatorPath(t)
	listener, err := ListenOperator(path, os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	listener.Close()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "replacement" {
		t.Fatal("close removed a replacement inode", err)
	}
}

func TestOperatorStaleSocketRejectsUnexpectedGroupBeforeRemoval(t *testing.T) {
	path := operatorPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	if err := os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	if err := staleOperatorSocket(path, os.Getgid()+1); err == nil {
		t.Fatal("removed a socket of an unexpected group")
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("unexpected-group socket was removed", err)
	}
}
