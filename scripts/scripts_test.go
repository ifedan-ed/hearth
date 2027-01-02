// Package scripts holds the tests of the shell scripts in this folder:
// each runs a copy of the script in a folder of its own, with made-up
// programs in place of the ones that reach a cluster, a container or a
// server.
package scripts

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// scriptRun is a folder with a copy of one script, and a bin folder that
// comes first on its PATH.
type scriptRun struct {
	t        *testing.T
	dir, bin string
}

func newScriptRun(t *testing.T, script string) *scriptRun {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	dir := t.TempDir()
	r := &scriptRun{t: t, dir: dir, bin: filepath.Join(dir, "bin")}
	raw, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	r.write("scripts/"+script, string(raw))
	// The guard that keeps tests off the live server: nothing real is
	// reached here.
	r.write("scripts/lib/not-here.sh", "")
	return r
}

// write writes an executable file, its path relative to the folder.
func (r *scriptRun) write(path, content string) {
	r.t.Helper()
	path = filepath.Join(r.dir, path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		r.t.Fatal(err)
	}
}

func (r *scriptRun) read(path string) string {
	raw, _ := os.ReadFile(filepath.Join(r.dir, path))
	return string(raw)
}

// run runs the copy; DIR in the made-up programs' environment is the folder.
func (r *scriptRun) run(env []string, script string, args ...string) (int, string) {
	r.t.Helper()
	cmd := exec.Command("bash", append([]string{"scripts/" + script}, args...)...)
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "DIR="+r.dir, "PATH="+r.bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.CombinedOutput()
	r.t.Logf("%s: %v\n%s", script, err, out)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), string(out)
	} else if err != nil {
		r.t.Fatal(err)
	}
	return 0, string(out)
}

// TestKubernetesLeavesWhatWasThere: on a cluster that already has one of
// the test's namespaces the script stops, and removes only those it made.
func TestKubernetesLeavesWhatWasThere(t *testing.T) {
	for there, wantDeleted := range map[string]string{
		"hearth":        "",
		"hearth-deps":   "hearth",
		"hearth-client": "hearth hearth-deps",
	} {
		t.Run(there, func(t *testing.T) {
			r := newScriptRun(t, "test-kubernetes.sh")
			r.write("scripts/ci/chart-tools.sh", "#!/bin/sh\necho \"$DIR/bin\"\n")
			// A cluster with the one namespace; everything asked of it is logged.
			r.write("bin/kubectl", `#!/bin/sh
echo "kubectl $*" >> "$DIR/log"
[ "$1 $2 $3" != "create namespace $THERE" ]
`)
			r.write("bin/helm", "#!/bin/sh\necho \"helm $*\" >> \"$DIR/log\"\n")
			code, _ := r.run([]string{"KUBECONFIG=" + r.dir + "/none", "HEARTH_IMAGE=hearth:test", "KEEP=", "THERE=" + there}, "test-kubernetes.sh")
			if code == 0 {
				t.Error("the script went on beside what was there")
			}
			deleted, uninstalled := "", false
			for _, line := range strings.Split(r.read("log"), "\n") {
				if rest, ok := strings.CutPrefix(line, "kubectl delete namespace "); ok {
					deleted, _, _ = strings.Cut(rest, " --")
				}
				uninstalled = uninstalled || strings.HasPrefix(line, "helm uninstall")
			}
			if deleted != wantDeleted {
				t.Errorf("removed namespaces %q, want %q", deleted, wantDeleted)
			}
			if there == "hearth" && uninstalled {
				t.Error("the Hearth that was there was uninstalled")
			}
		})
	}
}

// TestSyncProofTakesBackOnlyItsOwn: when the sync client fails half way,
// the run's folder leaves the server and its trash and the app password
// is revoked; a trash item with a name like the folder's stays.
func TestSyncProofTakesBackOnlyItsOwn(t *testing.T) {
	for _, tool := range []string{"curl", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	var mu sync.Mutex
	var gone []string // what was deleted, in order
	folder := ""      // the run's folder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		switch {
		case req.Method == "DELETE":
			gone = append(gone, req.URL.Path)
		case req.Method == "MKCOL":
			folder = filepath.Base(req.URL.Path)
		case req.URL.Path == "/api/v1/auth/signin":
			answer(map[string]any{"csrf": "c"})
		case req.URL.Path == "/api/v1/me/app-passwords":
			answer(map[string]any{"secret": "s", "appPassword": map[string]any{"id": 7}})
		case req.URL.Path == "/api/v1/trash":
			answer(map[string]any{"items": []map[string]any{{"id": 1, "name": "Sync-proof-results.xlsx"}, {"id": 2, "name": folder}}})
		}
	}))
	defer srv.Close()
	r := newScriptRun(t, "sync-proof.sh")
	r.write("bin/docker", "#!/bin/sh\nexit 1\n")
	r.write("src/a.txt", "a")
	r.write("pw", "p")
	if code, _ := r.run(nil, "sync-proof.sh", srv.URL, "ana", r.dir+"/pw", r.dir+"/src"); code == 0 {
		t.Error("exit 0 although the sync client failed")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"/remote.php/dav/files/ana/" + folder, "/api/v1/trash/2", "/api/v1/me/app-passwords/7"}
	if folder == "" || !slices.Equal(gone, want) {
		t.Errorf("deleted %q, want %q", gone, want)
	}
}

// TestBuildsDownSparesAStranger: a process number left in the folder that
// is somebody else's by now is not stopped.
func TestBuildsDownSparesAStranger(t *testing.T) {
	r := newScriptRun(t, "bench/builds.sh")
	r.write("bin/docker", "#!/bin/sh\n")
	r.write("bin/git", "#!/bin/sh\n")
	stranger := exec.Command("sleep", "60")
	if err := stranger.Start(); err != nil {
		t.Skip(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- stranger.Wait() }()
	defer func() { _ = stranger.Process.Kill() }()
	r.write("builds/a/hearth", "a build")
	r.write("builds/a.pid", strconv.Itoa(stranger.Process.Pid)+"\n")
	if code, _ := r.run([]string{"BENCH_BUILDS_DIR=" + r.dir + "/builds"}, "bench/builds.sh", "down"); code != 0 {
		t.Errorf("exit %d", code)
	}
	// down waits a second after its signals, so an end would be seen here.
	select {
	case err := <-ended:
		t.Errorf("the other process was stopped: %v", err)
	default:
	}
}

// TestClientsFailAloud: litmus failing, and a folder that did not arrive
// whole, each end test-clients.sh with a failure.
func TestClientsFailAloud(t *testing.T) {
	for name, c := range map[string]struct{ litmus, want string }{
		"litmus fails":         {"1", "FAIL: litmus"},
		"the sync lost a file": {"0", "FAIL: up and down"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newScriptRun(t, "test-clients.sh")
			r.write("scripts/lib/test-ready.py", "")
			// Every container starts and answers; the sync client copies nothing.
			r.write("bin/docker", `#!/bin/sh
case "$*" in
port*) echo 127.0.0.1:1 ;;
*" litmus "*) exit "$LITMUS" ;;
esac
`)
			r.write("bin/go", "#!/bin/sh\ncp \"$DIR/hearth\" \"$3\"\n")
			r.write("hearth", "#!/bin/sh\n[ \"$1\" != serve ] || exec sleep 60\ncat > /dev/null\n")
			r.write("bin/curl", "#!/bin/sh\n")
			r.write("bin/python3", "#!/bin/sh\necho 1\n")
			code, out := r.run([]string{"LITMUS=" + c.litmus, "SKIP_LITMUS="}, "test-clients.sh")
			if code == 0 || !strings.Contains(out, c.want) {
				t.Errorf("exit %d, want a failure that says %q", code, c.want)
			}
		})
	}
}

// release counts only the full installs that built their own image: those
// that took an earlier run's have another title.
func TestReleaseCountsOnlyItsOwnImage(t *testing.T) {
	install, err := os.ReadFile("../.github/workflows/full-install.yml")
	if err != nil {
		t.Fatal(err)
	}
	release, err := os.ReadFile("../.github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(install), "\nrun-name: full install${{ inputs.image_run != '' && ") {
		t.Error("a full install with an earlier run's image does not say so in its title")
	}
	if !strings.Contains(string(release), `select(.displayTitle == "full install")`) {
		t.Error("release counts full installs whatever image they took")
	}
}
