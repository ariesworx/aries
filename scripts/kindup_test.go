package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/exectest"
)

const kindDown = "../deploy/helm/aries/examples/kind/down.sh"

// fakeCluster stands in for kubectl, helm, kind and docker: each logs
// its argv, and answers what up.sh and down.sh ask before they change a
// cluster from FAKE_* variables.
const fakeCluster = `#!/bin/sh
printf '%s %s\n' "${0##*/}" "$*" >>"$FAKE_LOG"
case "${0##*/} $*" in
"kubectl config get-contexts -o name") printf '%s\n' "${FAKE_CONTEXTS:-}" ;;
"helm --kube-context "*" status "*) [ -n "${FAKE_RELEASE:-}" ] ;;
"kubectl --context "*" get namespace "*) [ -n "${FAKE_NAMESPACE:-}" ] ;;
"kubectl --context "*" get secret/"*) printf '%s' "${FAKE_TAKEN:-}" ;;
"kind get clusters") printf '%s\n' "${FAKE_CLUSTERS:-}" ;;
"docker info") ;;
*) ;;
esac
`

// clusterRun is a run of up.sh or down.sh against the stand-ins.
type clusterRun struct{ bin, log, home string }

func newClusterRun(t *testing.T) clusterRun {
	t.Helper()
	root := t.TempDir()
	r := clusterRun{bin: filepath.Join(root, "bin"), log: filepath.Join(root, "log"), home: filepath.Join(root, "home")}
	for _, d := range []string{r.bin, r.home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"kubectl", "helm", "kind", "docker", "aries"} {
		if err := exectest.WriteFile(filepath.Join(r.bin, name), []byte(fakeCluster), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r clusterRun) run(t *testing.T, script string, env map[string]string, args ...string) (out string, ok bool, log []string) {
	t.Helper()
	cmd := exec.Command("sh", append([]string{script}, args...)...) //nolint:gosec // the repository's scripts
	cmd.Env = []string{"PATH=" + r.bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + r.home, "FAKE_LOG=" + r.log}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	b, err := cmd.CombinedOutput()
	if raw, rerr := os.ReadFile(r.log); rerr == nil {
		log = strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	}
	return string(b), err == nil, log
}

// changed reports whether the log holds a command that would change a
// cluster: anything but the reads up.sh makes before it writes.
func changed(log []string) bool {
	for _, l := range log {
		switch {
		case l == "", l == "docker info", l == "kind get clusters", l == "kubectl config get-contexts -o name",
			strings.HasPrefix(l, "helm --kube-context ctx status "), strings.HasPrefix(l, "kubectl --context ctx get "),
			strings.HasPrefix(l, "kubectl --context ctx -n aries get "):
		default:
			return true
		}
	}
	return false
}

// TestKindUpRefuses: up.sh refuses, before it changes any cluster or
// writes into DIR, a DIR of someone else's, a kind cluster it did not
// make, and, in a cluster named with --context, a release or an object
// of the names it makes.
func TestKindUpRefuses(t *testing.T) {
	t.Parallel()
	image := []string{"--image", "ghcr.io/example/ariesd@sha256:" + strings.Repeat("0", 64)}
	tests := []struct {
		name  string
		files []string
		env   map[string]string
		args  []string
		want  string
	}{
		{"a directory with files", []string{"main.go"}, nil, nil, "is not empty"},
		{"a directory with a hidden file", []string{".git"}, nil, nil, "is not empty"},
		{"a kind cluster it did not make", nil, map[string]string{"FAKE_CLUSTERS": "other\naries-eval"}, nil, "exists already"},
		{"a release", nil, map[string]string{"FAKE_CONTEXTS": "ctx", "FAKE_RELEASE": "1"}, append([]string{"--yes", "--context", "ctx"}, image...), "has a release aries"},
		{"objects it makes", nil, map[string]string{"FAKE_CONTEXTS": "ctx", "FAKE_NAMESPACE": "1", "FAKE_TAKEN": "secret/aries-dsn\n"}, append([]string{"--yes", "--context", "ctx"}, image...), "already holds what up.sh makes: secret/aries-dsn"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newClusterRun(t)
			dir := filepath.Join(r.home, "eval")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			for _, f := range tt.files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte("mine"), 0o644); err != nil { //nolint:gosec // a person's file, which up.sh must leave alone
					t.Fatal(err)
				}
			}
			out, ok, log := r.run(t, "../"+kindUp, tt.env, append(tt.args, "--dir", dir)...)
			if ok || !strings.Contains(out, tt.want) || !strings.Contains(out, "up.sh: fix: ") {
				t.Errorf("ok %v, want a refusal naming %q with a fix:\n%s", ok, tt.want, out)
			}
			if changed(log) {
				t.Errorf("up.sh changed a cluster before it refused: %q", log)
			}
			left, _ := os.ReadDir(dir)
			var names []string
			for _, e := range left {
				names = append(names, e.Name())
			}
			if !slices.Equal(names, tt.files) {
				t.Errorf("DIR holds %v after the refusal, want %v", names, tt.files)
			}
			if fi, err := os.Stat(filepath.Join(dir, "main.go")); err == nil && fi.Mode().Perm() != 0o644 {
				t.Errorf("up.sh changed a file of the person's")
			}
		})
	}
}

// TestKindUpAccepts: a new DIR, an empty one and one holding only the key
// a down.sh --keep left each go through, against stand-ins, and state
// says whether up.sh made DIR: a new one and the kept key's are its own,
// an empty one is the person's. The kept key is used, not made again.
func TestKindUpAccepts(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	if out, err := exec.Command("openssl", "version").Output(); err != nil || !strings.HasPrefix(string(out), "OpenSSL 3.") {
		t.Skip("no OpenSSL 3")
	}
	image := "ghcr.io/example/ariesd@sha256:" + strings.Repeat("0", 64)
	for _, tt := range []struct {
		name, made string
		before     func(t *testing.T, dir string)
	}{
		{"a new DIR", "1", func(*testing.T, string) {}},
		{"an empty DIR", "0", func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}},
		{"a DIR holding only the kept key", "1", func(t *testing.T, dir string) {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("ssh-keygen", "-q", "-t", "ecdsa", "-b", "384", "-N", "", "-C", "admin", "-f", filepath.Join(dir, "admin.key")).CombinedOutput(); err != nil { //nolint:gosec // fixed arguments and the test's own directory
				t.Fatalf("ssh-keygen: %v: %s", err, out)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newClusterRun(t)
			dir := filepath.Join(r.home, "eval")
			tt.before(t, dir)
			pub, _ := os.ReadFile(filepath.Join(dir, "admin.key.pub")) //nolint:gosec // the test's own directory
			out, ok, _ := r.run(t, "../"+kindUp, nil, "--yes", "--image", image, "--dir", dir)
			if !ok {
				t.Fatalf("up.sh failed:\n%s", out)
			}
			state, err := os.ReadFile(filepath.Join(dir, "state")) //nolint:gosec // the test's own directory
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(state), "\ndir_made="+tt.made+"\n") || !strings.Contains(string(state), "\nkey=admin.key\n") {
				t.Errorf("state:\n%s\nwant dir_made=%s and key=admin.key", state, tt.made)
			}
			if after, _ := os.ReadFile(filepath.Join(dir, "admin.key.pub")); pub != nil && string(after) != string(pub) { //nolint:gosec // the test's own directory
				t.Errorf("up.sh made the kept key again")
			}
			if _, err := os.Stat(filepath.Join(dir, ".aries.yaml")); err != nil {
				t.Errorf("no .aries.yaml: %v", err)
			}
		})
	}
}

// TestKindDownRefusesOddKey: a state whose key= is not a name up.sh
// writes stops down.sh before it removes anything.
func TestKindDownRefusesOddKey(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"../x.key", "sub/admin.key", ".key", "Admin.key", "admin"} {
		r := newClusterRun(t)
		dir := filepath.Join(r.home, "eval")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		state := "kind=kind\ncluster=aries-eval\nnamespace=aries\nrelease=aries\nnamespace_made=1\ndir_made=1\nkey=" + key + "\n"
		if err := os.WriteFile(filepath.Join(dir, "state"), []byte(state), 0o600); err != nil {
			t.Fatal(err)
		}
		out, ok, log := r.run(t, kindDown, map[string]string{"FAKE_CLUSTERS": "aries-eval"}, "--yes", "--dir", dir)
		if ok || !strings.Contains(out, "not a name up.sh writes") || len(log) > 0 && log[0] != "" {
			t.Errorf("key=%s: ok %v, log %q, output:\n%s", key, ok, log, out)
		}
	}
}

// TestKindDownOldState: a state from an earlier up.sh, with no dir_made
// or key lines, leaves DIR and its key, and says so.
func TestKindDownOldState(t *testing.T) {
	t.Parallel()
	r := newClusterRun(t)
	dir := filepath.Join(r.home, "eval")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for f, body := range map[string]string{"state": "kind=kind\ncluster=aries-eval\nnamespace=aries\nrelease=aries\n", "admin.key": "x", "ca.crt": "x"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, ok, _ := r.run(t, kindDown, map[string]string{"FAKE_CLUSTERS": "aries-eval"}, "--yes", "--dir", dir)
	if !ok || !strings.Contains(out, "from an earlier up.sh") {
		t.Errorf("ok %v, output:\n%s", ok, out)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "admin.key" {
		t.Errorf("DIR holds %v, want the key alone", entries)
	}
}

// TestKindDown: down.sh removes what DIR/state names and nothing else:
// the namespace only when up.sh made it, otherwise each object up.sh
// made; up.sh's files in DIR by name, DIR when up.sh made it, and the
// key it made unless --keep.
func TestKindDown(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		state     string
		args      []string
		wantCmd   string
		noCmd     string
		wantLeft  []string
		wantNoDir bool
	}{
		{"kind", "kind=kind\ncluster=aries-eval\nnamespace_made=1\nnamespace=aries\nrelease=aries\ndir_made=1\nkey=admin.key\n", nil,
			"kind delete cluster --name aries-eval", "", nil, true},
		{"kind, keeping the key", "kind=kind\ncluster=aries-eval\nnamespace_made=1\nnamespace=aries\nrelease=aries\ndir_made=1\nkey=admin.key\n", []string{"--keep"},
			"kind delete cluster --name aries-eval", "", []string{"admin.key", "admin.key.pub", "notes.txt"}, false},
		{"context, its namespace", "kind=context\ncontext=ctx\nnamespace_made=1\nnamespace=aries\nrelease=aries\ndir_made=1\n", nil,
			"kubectl --context ctx delete namespace aries", "", []string{"admin.key", "admin.key.pub", "notes.txt"}, false},
		{"context, a namespace not its own", "kind=context\ncontext=ctx\nnamespace_made=0\nnamespace=aries\nrelease=aries\ndir_made=0\nkey=admin.key\n", nil,
			"kubectl --context ctx -n aries delete --ignore-not-found --wait=true job/aries-control-init job/aries-upgrade-dump configmap/aries-hooks", "delete namespace", []string{"notes.txt"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newClusterRun(t)
			dir := filepath.Join(r.home, "eval")
			if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o700); err != nil {
				t.Fatal(err)
			}
			for _, f := range []string{"state", "ca.crt", ".aries.yaml", "install.yaml", "bin/aries", "admin.key", "admin.key.pub"} {
				body := "x"
				if f == "state" {
					body = tt.state
				}
				if err := os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// A file of the person's, which down.sh must leave, as it does
			// DIR that holds it. Left out where DIR must go.
			if !tt.wantNoDir {
				if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("mine"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out, ok, log := r.run(t, kindDown, map[string]string{"FAKE_CLUSTERS": "aries-eval"}, append([]string{"--yes", "--dir", dir}, tt.args...)...)
			if !ok {
				t.Fatalf("down.sh failed:\n%s", out)
			}
			all := strings.Join(log, "\n")
			if !strings.Contains(all, tt.wantCmd) || (tt.noCmd != "" && strings.Contains(all, tt.noCmd)) {
				t.Errorf("ran\n%s\nwant %q%s", all, tt.wantCmd, map[bool]string{true: ", and no " + tt.noCmd}[tt.noCmd != ""])
			}
			entries, err := os.ReadDir(dir)
			if tt.wantNoDir {
				if !os.IsNotExist(err) {
					t.Errorf("DIR is still there: %v", entries)
				}
				return
			}
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			if !slices.Equal(names, tt.wantLeft) {
				t.Errorf("DIR holds %v, want %v", names, tt.wantLeft)
			}
		})
	}
}
