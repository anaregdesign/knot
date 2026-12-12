package store

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/anaregdesign/knot/pb/knot/v1/knotv1connect"
	"github.com/anaregdesign/knot/sdk"
	"github.com/anaregdesign/knot/store/internal/config"
)

// TestStoreProcess only listens when spawned by TestProcessRecovery.
func TestStoreProcess(t *testing.T) {
	mode, child := os.LookupEnv("KNOT_TEST_CHILD")
	if !child {
		return
	}
	c, err := config.Load(os.LookupEnv)
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp", c.Listen)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	n, err := openNode(t.Context(), c, slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = n.close() }()
	stage := os.Getenv("KNOT_TEST_STAGE")
	signal := func(phase string) error {
		return os.WriteFile(filepath.Join(stage, phase), nil, 0o600)
	}
	if mode == "before" || mode == "withhold" {
		next := n.server.Handler
		n.server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != knotv1connect.StoreServicePutProcedure {
				next.ServeHTTP(w, r)
				return
			}
			if mode == "withhold" {
				response := httptest.NewRecorder()
				next.ServeHTTP(response, r)
				if response.Code != http.StatusOK {
					http.Error(w, response.Body.String(), response.Code)
					return
				}
			}
			if err := signal("boundary"); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			<-r.Context().Done()
		})
	}
	if err := signal("ready"); err != nil {
		t.Fatal(err)
	}
	if err := n.serve(t.Context(), l); err != nil {
		t.Fatal(err)
	}
}

func TestProcessRecovery(t *testing.T) {
	pki := newTestPKI(t)
	cert := pki.issue(t, "replica/0")
	clientCert := pki.issue(t, "client/recovery")
	l := listenLocal(t)
	addr := l.Addr().String()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	endpoint := "https://" + addr
	db := filepath.Join(t.TempDir(), "db")
	spawn := func(mode string, bootstrap bool) (kill func(), boundary func() bool) {
		t.Helper()
		stage := t.TempDir()
		cmd := exec.Command(os.Args[0], "-test.run=^TestStoreProcess$")
		cmd.Env = append(os.Environ(),
			"KNOT_TEST_CHILD="+mode, "KNOT_TEST_STAGE="+stage,
			"KNOT_CLUSTER="+testCluster, "KNOT_LISTEN="+addr, "KNOT_PEERS="+endpoint, "KNOT_MEMBER_ID=0",
			"KNOT_DB="+db, "KNOT_CA="+cert.ca, "KNOT_CERT="+cert.cert, "KNOT_KEY="+cert.key,
			"KNOT_BOOTSTRAP="+strconv.FormatBool(bootstrap), "KNOT_COMPACT_MODE=off",
		)
		var log bytes.Buffer
		cmd.Stdout, cmd.Stderr = &log, &log
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		stop := func() {
			t.Helper()
			if cmd.ProcessState != nil {
				return
			}
			if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Error(err)
			}
			var exit *exec.ExitError
			if err := cmd.Wait(); !errors.As(err, &exit) || exit.ProcessState.Exited() {
				t.Errorf("Store did not die from a process signal: %v, %s", err, &log)
			}
		}
		t.Cleanup(func() {
			stop()
			if t.Failed() && log.Len() != 0 {
				t.Log(log.String())
			}
		})
		exists := func(file string) bool {
			_, err := os.Stat(filepath.Join(stage, file))
			return err == nil
		}
		await(t, mode+" Store reopen", func() bool { return exists("ready") })
		return stop, func() bool { return exists("boundary") }
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	for i, mode := range []string{"before", "withhold"} {
		stop, boundary := spawn(mode, i == 0)
		client := testClient(t, clientCert, endpoint)
		result := make(chan error, 1)
		go func() { result <- client.Put(ctx, "process", []byte(mode), []byte("durable")) }()
		await(t, mode+" request boundary", boundary)
		stop()
		var failure *sdk.MutationError
		if err := <-result; !errors.As(err, &failure) || !failure.Unknown {
			t.Fatalf("killed RPC must have unknown outcome: %v", err)
		}
	}
	stop, _ := spawn("serve", false)
	client := testClient(t, clientCert, endpoint)
	read := func(client *sdk.Client, key string, want bool) {
		t.Helper()
		value, present, err := client.Read(ctx, "process", []byte(key))
		if err != nil || present != want || present && string(value) != "durable" {
			t.Fatalf("recovered %q: %v, %q, %v", key, present, value, err)
		}
	}
	read(client, "before", false)
	read(client, "withhold", true)
	if err := client.Put(ctx, "process", []byte("acknowledged"), []byte("durable")); err != nil {
		t.Fatal(err)
	}
	stop()
	spawn("serve", false)
	read(testClient(t, clientCert, endpoint), "acknowledged", true)
}
