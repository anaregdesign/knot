package store

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/anaregdesign/knot/sdk"
)

func TestReleaseImage(t *testing.T) {
	image := os.Getenv("KNOT_TEST_IMAGE")
	if image == "" {
		t.Skip("KNOT_TEST_IMAGE is not set")
	}
	docker := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %v: %v\n%s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	volume := docker("volume", "create")
	t.Cleanup(func() { docker("volume", "rm", volume) })
	pki := newTestPKI(t)
	replica := pki.issue(t, "replica/0")
	public := pki.issue(t, "client/release")
	var running string
	t.Cleanup(func() {
		if running != "" {
			if t.Failed() {
				t.Log(docker("logs", running))
			}
			docker("rm", "--force", running)
		}
	})
	args := []string{"run", "--detach", "--pull=never", "--read-only", "--publish", "127.0.0.1::8443",
		"--mount", "type=volume,src=" + volume + ",dst=/var/lib/knot",
		"--env", "KNOT_CLUSTER=" + testCluster, "--env", "KNOT_MEMBER_ID=0",
		"--env", "KNOT_PEERS=https://localhost:8443", "--env", "KNOT_DB=/var/lib/knot/db"}
	for _, cred := range []struct{ env, file, name string }{
		{"KNOT_CA", replica.ca, "ca.pem"},
		{"KNOT_CERT", replica.cert, "cert.pem"},
		{"KNOT_KEY", replica.key, "key.pem"},
	} {
		if err := os.Chmod(cred.file, 0o644); err != nil {
			t.Fatal(err)
		}
		path := "/run/knot/tls/" + cred.name
		args = append(args, "--mount", "type=bind,src="+cred.file+",dst="+path+",readonly",
			"--env", cred.env+"="+path)
	}
	start := func(bootstrap bool) *sdk.Client {
		t.Helper()
		running = docker(append(args, "--env", "KNOT_BOOTSTRAP="+strconv.FormatBool(bootstrap), "--", image)...)
		client := testClient(t, public, "https://"+docker("port", running, "8443/tcp"))
		await(t, "release image answering mTLS reads", func() bool {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, _, err := client.Read(ctx, "release", []byte("ready"))
			return err == nil
		})
		return client
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	key := []byte("persisted")
	assertState := func(client *sdk.Client, want bool) {
		t.Helper()
		value, found, err := client.Read(ctx, "release", key)
		if err != nil || found != want || len(value) != 0 {
			t.Fatalf("release image read: %q, found=%t, err=%v", value, found, err)
		}
	}
	client := start(true)
	assertState(client, false)
	if err := client.Put(ctx, "release", key, nil); err != nil {
		t.Fatal(err)
	}
	docker("stop", "--time", "10", running)
	if code := docker("inspect", "--format", "{{.State.ExitCode}}", running); code != "0" {
		t.Fatalf("release image did not stop cleanly (exit %s)", code)
	}
	docker("rm", running)
	client.CloseIdleConnections()
	client = start(false)
	assertState(client, true)
	if err := client.Delete(ctx, "release", key); err != nil {
		t.Fatal(err)
	}
	assertState(client, false)
}
