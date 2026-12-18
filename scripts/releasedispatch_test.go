package scripts_test

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/ariesworx/aries/internal/exectest"
)

// releaseDispatchScript is the script beside this test, which
// .github/workflows/release-dispatch.yml runs (RELEASING.md, Dispatching
// a release downstream).
const releaseDispatchScript = "release-dispatch.sh"

// fakeAPI is where the stand-in curl says it is: nothing connects to it.
const fakeAPI = "https://api.example.test"

// fakeCurl stands in for curl: it logs each call (its method, its URL,
// the Authorization header from the file -H @FILE names, the body it read
// from stdin, and its whole argv) to $FAKE_LOG, and answers from
// $FAKE_RESPONSES, a file per "METHOD PATH" with the status on its first
// line and the body after it. A call it has no file for is a 404. A call
// that is $FAKE_BLOCK touches $FAKE_BLOCKED and hangs, as a request in
// flight does.
const fakeCurl = `#!/bin/sh
printf 'argv curl %s\n' "$*" >>"$FAKE_LOG"
method=GET out= hdr= data= url=
while [ $# -gt 0 ]; do
	case $1 in
	-X) method=$2; shift ;;
	-H) hdr=${2#@}; shift ;;
	-o) out=$2; shift ;;
	-w | --max-time | --proto) shift ;;
	--data-binary) data=1; shift ;;
	-*) ;;
	*) url=$1 ;;
	esac
	shift
done
path=${url#"$FAKE_API"}
printf 'call %s %s\n' "$method" "$path" >>"$FAKE_LOG"
if [ -n "$hdr" ]; then
	printf 'auth %s\n' "$(sed -n 's/^Authorization: //p' "$hdr")" >>"$FAKE_LOG"
	printf 'hdrmode %s\n' "$(ls -ln "$hdr" | cut -c1-10)" >>"$FAKE_LOG"
fi
if [ -n "$data" ]; then
	printf 'body %s\n' "$(cat)" >>"$FAKE_LOG"
fi
if [ -n "${FAKE_BLOCK:-}" ] && [ "$method $path" = "$FAKE_BLOCK" ]; then
	: >"$FAKE_BLOCKED"
	sleep 60
fi
f="$FAKE_RESPONSES/$(printf '%s %s' "$method" "$path" | tr ' /' '__')"
if [ -f "$f" ]; then
	status=$(sed -n 1p "$f")
	sed 1d "$f" >"$out"
else
	status=404
	printf '{"message":"Not Found"}' >"$out"
fi
printf '%s' "$status"
`

// fakeOpenssl stands in for openssl: base64 -A is the real encoding, and
// dgst logs its argv, what it was asked to sign and the key file's mode,
// and signs with the bytes "fake-signature".
const fakeOpenssl = `#!/bin/sh
printf 'argv openssl %s\n' "$*" >>"$FAKE_LOG"
case $1 in
base64) base64 | tr -d '\n' ;;
dgst)
	key=
	while [ $# -gt 0 ]; do
		case $1 in -sign) key=$2; shift ;; esac
		shift
	done
	printf 'signed %s\n' "$(cat)" >>"$FAKE_LOG"
	printf 'keymode %s\n' "$(ls -ln "$key" | cut -c1-10)" >>"$FAKE_LOG"
	if [ -n "$FAKE_SIGN_FAIL" ]; then echo 'unable to load key' >&2; exit 1; fi
	printf 'fake-signature'
	;;
*) exit 1 ;;
esac
`

// testAppKey is a PEM block of the shape the script checks for; the
// stand-in openssl never reads it.
const testAppKey = "-----BEGIN RSA PRIVATE KEY-----\nTUlJRWZha2VrZXlmb3J0ZXN0cw==\n-----END RSA PRIVATE KEY-----" //nolint:gosec // not a key: base64 of text, which the stand-in openssl never reads

// releaseDispatch is one run of the script against the stand-ins.
type releaseDispatch struct {
	dir, log, responses, output, tmp string
}

func newReleaseDispatch(t *testing.T) releaseDispatch {
	t.Helper()
	root := t.TempDir()
	r := releaseDispatch{
		dir:       filepath.Join(root, "fake"),
		log:       filepath.Join(root, "log"),
		responses: filepath.Join(root, "responses"),
		output:    filepath.Join(root, "output"),
		tmp:       filepath.Join(root, "tmp"),
	}
	for _, d := range []string{r.dir, r.responses, r.tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"curl": fakeCurl, "openssl": fakeOpenssl} {
		if err := exectest.WriteFile(filepath.Join(r.dir, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

// respond has the stand-in API answer METHOD PATH with status and body.
func (r releaseDispatch) respond(t *testing.T, method, path string, status int, body string) {
	t.Helper()
	name := strings.NewReplacer(" ", "_", "/", "_").Replace(method + " " + path)
	if err := os.WriteFile(filepath.Join(r.responses, name), []byte(strconv.Itoa(status)+"\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// run runs the script's mode with env and returns its output, whether it
// succeeded and the stand-ins' log.
func (r releaseDispatch) run(t *testing.T, mode string, env map[string]string) (out string, ok bool, log []string) {
	t.Helper()
	b, err := r.command(mode, env).CombinedOutput()
	log = r.finished(t)
	return string(b), err == nil, log
}

// command is the script's mode with env, against the stand-ins.
func (r releaseDispatch) command(mode string, env map[string]string) *exec.Cmd {
	cmd := exec.Command("sh", releaseDispatchScript, mode) //nolint:gosec // the repository's script
	cmd.Env = []string{
		"PATH=" + r.dir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"TMPDIR=" + r.tmp,
		"FAKE_LOG=" + r.log,
		"FAKE_RESPONSES=" + r.responses,
		"FAKE_API=" + fakeAPI,
		"GITHUB_API_URL=" + fakeAPI,
		"GITHUB_OUTPUT=" + r.output,
	}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return cmd
}

// finished checks the script took its temporary files with it, whatever
// happened, and returns the stand-ins' log.
func (r releaseDispatch) finished(t *testing.T) (log []string) {
	t.Helper()
	if b, err := os.ReadFile(r.log); err == nil {
		log = strings.Split(strings.TrimSuffix(string(b), "\n"), "\n")
	}
	if left, _ := os.ReadDir(r.tmp); len(left) > 0 {
		t.Errorf("the script left %d entries in TMPDIR, the first %s", len(left), left[0].Name())
	}
	return log
}

// calls are the log's API calls, as "METHOD PATH".
func dispatchCalls(log []string) []string {
	var out []string
	for _, l := range log {
		if c, ok := strings.CutPrefix(l, "call "); ok {
			out = append(out, c)
		}
	}
	return out
}

// logged are the log's lines of a kind ("auth", "body", "argv", …).
func dispatchLogged(log []string, kind string) []string {
	var out []string
	for _, l := range log {
		if v, ok := strings.CutPrefix(l, kind+" "); ok {
			out = append(out, v)
		}
	}
	return out
}

func skipReleaseDispatch(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("scripts/release-dispatch.sh runs on GitHub's Ubuntu runners")
	}
	for _, tool := range []string{"sh", "jq", "base64", "date", "mktemp"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s: %v", tool, err)
		}
	}
}

// release is the stand-in API's answer for a release.
func releaseJSON(tag string, draft, pre bool, assets ...string) string {
	type asset struct {
		Name string `json:"name"`
	}
	r := struct {
		Tag    string  `json:"tag_name"`
		Draft  bool    `json:"draft"`
		Pre    bool    `json:"prerelease"`
		Assets []asset `json:"assets"`
	}{Tag: tag, Draft: draft, Pre: pre, Assets: []asset{}}
	for _, a := range assets {
		r.Assets = append(r.Assets, asset{a})
	}
	b, _ := json.Marshal(r)
	return string(b)
}

const readToken = "ghs_readtokenfortest0000"

// TestReleaseDispatchCheck holds the check job's choice: only a published,
// signed vX.Y.Z release from a successful hand-started run is passed on,
// unset variables skip and succeed, and anything else is a notice.
func TestReleaseDispatchCheck(t *testing.T) {
	t.Parallel()
	skipReleaseDispatch(t)
	const tag = "v1.2.3"
	signed := releaseJSON(tag, false, false, "checksums.txt", "checksums.txt.sig", "aries_1.2.3_linux_amd64.tar.gz")
	base := map[string]string{
		"RUN_EVENT":               "workflow_dispatch",
		"RUN_CONCLUSION":          "success",
		"RUN_PATH":                ".github/workflows/release.yml",
		"TAG":                     tag,
		"RELEASE_DISPATCH_REPO":   "example/deploy",
		"RELEASE_DISPATCH_APP_ID": "12345",
		"GITHUB_REPOSITORY":       "example/aries",
		"GH_TOKEN":                readToken,
	}
	with := func(kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return m
	}
	const (
		tagPath    = "/repos/example/aries/releases/tags/" + tag
		latestPath = "/repos/example/aries/releases/latest"
	)
	newer := releaseJSON("v1.3.0", false, false, "checksums.txt", "checksums.txt.sig")
	tests := []struct {
		name         string
		env          map[string]string
		status       int
		body         string
		latestStatus int
		latest       string // releases/latest's body, if latestStatus is set
		ok           bool
		pass         bool   // the tag is passed on to the dispatch job
		want         string // in the output
		readAPI      bool   // the release is read
		readLatest   bool   // and then the latest release
	}{
		{name: "published and signed", env: base, status: 200, body: signed, latestStatus: 200, latest: signed, ok: true, pass: true, readAPI: true, readLatest: true},
		{name: "not the latest release", env: base, status: 200, body: signed, latestStatus: 200, latest: newer, ok: true, want: "::notice::", readAPI: true, readLatest: true},
		{name: "no latest release", env: base, status: 200, body: signed, latestStatus: 404, latest: `{"message":"Not Found"}`, ok: true, want: "::notice::", readAPI: true, readLatest: true},
		{name: "latest fails", env: base, status: 200, body: signed, latestStatus: 502, latest: `{"message":"Bad Gateway"}`, want: "::error::", readAPI: true, readLatest: true},
		{name: "another workflow", env: with("RUN_PATH", ".github/workflows/other.yml"), ok: true, want: "::notice::"},
		{name: "no workflow path", env: with("RUN_PATH", ""), ok: true, want: "::notice::"},
		{name: "tag with a newline", env: with("TAG", "v1.2.3\nv9.9.9"), ok: true, want: "::notice::"},
		{name: "repo with a newline", env: with("RELEASE_DISPATCH_REPO", "example/deploy\nexample/other"), want: "fix:"},
		{name: "app id with a newline", env: with("RELEASE_DISPATCH_APP_ID", "12345\n6"), want: "fix:"},
		{name: "tag build run", env: with("RUN_EVENT", "push"), ok: true, want: "::notice::"},
		{name: "failed run", env: with("RUN_CONCLUSION", "failure"), ok: true, want: "::notice::"},
		{name: "cancelled run", env: with("RUN_CONCLUSION", "cancelled"), ok: true, want: "::notice::"},
		{name: "repo unset", env: with("RELEASE_DISPATCH_REPO", ""), ok: true, want: "::notice::"},
		{name: "app id unset", env: with("RELEASE_DISPATCH_APP_ID", ""), ok: true, want: "::notice::"},
		{name: "prerelease tag", env: with("TAG", "v1.2.3-rc.1"), ok: true, want: "::notice::"},
		{name: "not a tag", env: with("TAG", "main"), ok: true, want: "::notice::"},
		{name: "leading zero", env: with("TAG", "v1.02.3"), ok: true, want: "::notice::"},
		{name: "no release", env: base, status: 404, body: `{"message":"Not Found"}`, ok: true, want: "::notice::", readAPI: true},
		{name: "draft", env: base, status: 200, body: releaseJSON(tag, true, false, "checksums.txt.sig"), ok: true, want: "::notice::", readAPI: true},
		{name: "prerelease", env: base, status: 200, body: releaseJSON(tag, false, true, "checksums.txt.sig"), ok: true, want: "::notice::", readAPI: true},
		{name: "unsigned", env: base, status: 200, body: releaseJSON(tag, false, false, "checksums.txt"), ok: true, want: "::notice::", readAPI: true},
		{name: "another tag", env: base, status: 200, body: releaseJSON("v1.2.4", false, false, "checksums.txt.sig"), ok: true, want: "::notice::", readAPI: true},
		{name: "API fails", env: base, status: 502, body: `{"message":"Bad Gateway"}`, want: "::error::", readAPI: true},
		{name: "repo malformed", env: with("RELEASE_DISPATCH_REPO", "deploy"), want: "fix:"},
		{name: "app id malformed", env: with("RELEASE_DISPATCH_APP_ID", "12a"), want: "fix:"},
		{name: "API not https", env: with("GITHUB_API_URL", "http://api.example.test"), want: "::error::"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newReleaseDispatch(t)
			if tt.status != 0 {
				r.respond(t, "GET", tagPath, tt.status, tt.body)
			}
			if tt.latestStatus != 0 {
				r.respond(t, "GET", latestPath, tt.latestStatus, tt.latest)
			}
			out, ok, log := r.run(t, "check", tt.env)
			if ok != tt.ok {
				t.Fatalf("succeeded %v, want %v:\n%s", ok, tt.ok, out)
			}
			if tt.want != "" && !strings.Contains(out, tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, out)
			}
			got, _ := os.ReadFile(r.output)
			if want := "tag=" + tag + "\n"; tt.pass && string(got) != want {
				t.Errorf("GITHUB_OUTPUT is %q, want %q", got, want)
			} else if !tt.pass && len(got) > 0 {
				t.Errorf("GITHUB_OUTPUT is %q, want nothing: this run dispatches nothing", got)
			}
			c := dispatchCalls(log)
			if !tt.readAPI {
				if len(c) > 0 {
					t.Errorf("calls %v, want none", c)
				}
				return
			}
			want := []string{"GET " + tagPath}
			if tt.readLatest {
				want = append(want, "GET "+latestPath)
			}
			if !slices.Equal(c, want) {
				t.Errorf("calls %v, want %v", c, want)
			}
			for _, a := range dispatchLogged(log, "auth") {
				if a != "Bearer "+readToken {
					t.Errorf("Authorization %q, want the workflow's token", a)
				}
			}
			for _, a := range dispatchLogged(log, "argv") {
				if strings.Contains(a, readToken) {
					t.Errorf("the token is in an argv: %s", a)
				}
			}
		})
	}
}

const installToken = "ghs_installationtokenfortest"

// dispatchEnv is what the dispatch job gives the script.
func dispatchEnv(kv ...string) map[string]string {
	m := map[string]string{
		"TAG":                      "v1.2.3",
		"RELEASE_DISPATCH_REPO":    "example/deploy",
		"RELEASE_DISPATCH_APP_ID":  "12345",
		"RELEASE_DISPATCH_APP_KEY": testAppKey,
	}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// goodApp has the stand-in API answer as GitHub does for an App
// installed on example/deploy.
func goodApp(t *testing.T, r releaseDispatch) {
	t.Helper()
	r.respond(t, "GET", "/repos/example/deploy/installation", 200, `{"id":42,"app_id":12345}`)
	r.respond(t, "POST", "/app/installations/42/access_tokens", 201,
		`{"token":"`+installToken+`","expires_at":"2026-12-18T13:00:00Z","permissions":{"contents":"write","metadata":"read"},"repository_selection":"selected","repositories":[{"full_name":"example/deploy"}]}`)
	r.respond(t, "POST", "/repos/example/deploy/dispatches", 204, "")
	r.respond(t, "DELETE", "/installation/token", 204, "")
}

// TestReleaseDispatchSends holds the dispatch: the App's JWT, the
// installation found, a token narrowed to the one repository and
// contents: write, the dispatch sent with it and the token revoked, in
// that order, with every secret masked and none in an argv.
func TestReleaseDispatchSends(t *testing.T) {
	t.Parallel()
	skipReleaseDispatch(t)
	r := newReleaseDispatch(t)
	goodApp(t, r)
	before := time.Now().Unix()
	out, ok, log := r.run(t, "dispatch", dispatchEnv())
	if !ok {
		t.Fatalf("failed:\n%s", out)
	}
	want := []string{
		"GET /repos/example/deploy/installation",
		"POST /app/installations/42/access_tokens",
		"POST /repos/example/deploy/dispatches",
		"DELETE /installation/token",
	}
	if c := dispatchCalls(log); !slices.Equal(c, want) {
		t.Fatalf("calls %v, want %v", c, want)
	}
	auth := dispatchLogged(log, "auth")
	jwt, isBearer := strings.CutPrefix(auth[0], "Bearer ")
	if !isBearer {
		t.Fatalf("the installation is read with %q, want the App's JWT as a bearer", auth[0])
	}
	checkJWT(t, jwt, before, dispatchLogged(log, "signed"))
	if auth[1] != "Bearer "+jwt {
		t.Errorf("the token is requested with %q, want the JWT", auth[1])
	}
	for i := 2; i < 4; i++ {
		if auth[i] != "Bearer "+installToken {
			t.Errorf("%s is sent with %q, want the installation token", want[i], auth[i])
		}
	}
	bodies := dispatchLogged(log, "body")
	if len(bodies) != 2 {
		t.Fatalf("bodies %q, want the token request's and the dispatch's", bodies)
	}
	var req struct {
		Repositories []string          `json:"repositories"`
		Permissions  map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(bodies[0]), &req); err != nil {
		t.Fatalf("token request %q: %v", bodies[0], err)
	}
	if !slices.Equal(req.Repositories, []string{"deploy"}) || len(req.Permissions) != 1 || req.Permissions["contents"] != "write" {
		t.Errorf("token request %s, want the repository deploy alone and contents: write alone", bodies[0])
	}
	var dispatch struct {
		EventType string            `json:"event_type"`
		Payload   map[string]string `json:"client_payload"`
	}
	if err := json.Unmarshal([]byte(bodies[1]), &dispatch); err != nil {
		t.Fatalf("dispatch %q: %v", bodies[1], err)
	}
	if dispatch.EventType != "aries-release" || len(dispatch.Payload) != 1 || dispatch.Payload["version"] != "v1.2.3" {
		t.Errorf("dispatch %s, want aries-release with version v1.2.3", bodies[1])
	}
	// Masked before anything could print them.
	for _, secret := range []string{jwt, installToken} {
		if !strings.Contains(out, "::add-mask::"+secret+"\n") {
			t.Errorf("%.12s… is not masked:\n%s", secret, out)
		}
	}
	noSecretInArgv(t, log, jwt, installToken)
	for _, m := range append(dispatchLogged(log, "hdrmode"), dispatchLogged(log, "keymode")...) {
		if m != "-rw-------" {
			t.Errorf("a file holding a secret has mode %s, want -rw-------", m)
		}
	}
}

// checkJWT holds a JWT to what GitHub takes from an App: RS256, iss the
// App's id, iat a minute back and exp at most ten minutes after it,
// signed over its header and payload.
func checkJWT(t *testing.T, jwt string, before int64, signed []string) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("the JWT has %d parts, want 3", len(parts))
	}
	dec := func(s string) []byte {
		b, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatalf("%q is not unpadded base64url: %v", s, err)
		}
		return b
	}
	var header map[string]string
	if err := json.Unmarshal(dec(parts[0]), &header); err != nil || header["alg"] != "RS256" || header["typ"] != "JWT" {
		t.Errorf("header %s, want alg RS256 and typ JWT", dec(parts[0]))
	}
	var claims struct {
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
		Iss string `json:"iss"`
	}
	if err := json.Unmarshal(dec(parts[1]), &claims); err != nil {
		t.Fatalf("payload %s: %v", dec(parts[1]), err)
	}
	after := time.Now().Unix()
	if claims.Iss != "12345" {
		t.Errorf("iss %q, want the App's id", claims.Iss)
	}
	if claims.Iat < before-60-1 || claims.Iat > after-60 {
		t.Errorf("iat %d, want a minute before %d..%d", claims.Iat, before, after)
	}
	if d := claims.Exp - claims.Iat; d <= 0 || d > 600 {
		t.Errorf("exp is %d s after iat, want at most 600", d)
	}
	if string(dec(parts[2])) != "fake-signature" {
		t.Errorf("signature %q, want openssl's", dec(parts[2]))
	}
	if len(signed) != 1 || signed[0] != parts[0]+"."+parts[1] {
		t.Errorf("openssl signed %q, want the JWT's header and payload", signed)
	}
}

// noSecretInArgv fails if the key or any secret reached a command line.
func noSecretInArgv(t *testing.T, log []string, secrets ...string) {
	t.Helper()
	secrets = append(secrets, "TUlJRWZha2VrZXlmb3J0ZXN0cw")
	for _, a := range dispatchLogged(log, "argv") {
		for _, s := range secrets {
			if strings.Contains(a, s) {
				t.Errorf("a secret is in an argv: %.40s…", a)
			}
		}
	}
}

// TestReleaseDispatchFails holds the failures: the key missing fails with
// a fix and calls nothing, and once a token is issued it is revoked
// whatever failed after.
func TestReleaseDispatchFails(t *testing.T) {
	t.Parallel()
	skipReleaseDispatch(t)
	tests := []struct {
		name   string
		env    map[string]string
		setup  func(*testing.T, releaseDispatch)
		signFn bool
		want   string
		calls  []string
	}{
		{name: "no key", env: dispatchEnv("RELEASE_DISPATCH_APP_KEY", ""), want: "RELEASE_DISPATCH_APP_KEY"},
		{name: "key not PEM", env: dispatchEnv("RELEASE_DISPATCH_APP_KEY", "not a key"), want: "RELEASE_DISPATCH_APP_KEY"},
		{name: "repo unset", env: dispatchEnv("RELEASE_DISPATCH_REPO", ""), want: "RELEASE_DISPATCH_REPO"},
		{name: "tag not vX.Y.Z", env: dispatchEnv("TAG", "v1.2.3-rc.1"), want: "::error::"},
		{name: "tag with a newline", env: dispatchEnv("TAG", "v1.2.3\nv0.1.0"), want: "::error::"},
		{name: "repo with a newline", env: dispatchEnv("RELEASE_DISPATCH_REPO", "example/deploy\nexample/other"), want: "fix:"},
		{name: "key refused by openssl", env: dispatchEnv(), signFn: true, want: "fix:"},
		{
			name: "App not installed", env: dispatchEnv(), want: "fix:",
			calls: []string{"GET /repos/example/deploy/installation"},
		},
		{
			name: "dispatch refused", env: dispatchEnv(), want: "::error::",
			setup: func(t *testing.T, r releaseDispatch) {
				goodApp(t, r)
				r.respond(t, "POST", "/repos/example/deploy/dispatches", 403, `{"message":"Resource not accessible by integration"}`)
			},
			calls: []string{
				"GET /repos/example/deploy/installation",
				"POST /app/installations/42/access_tokens",
				"POST /repos/example/deploy/dispatches",
				"DELETE /installation/token",
			},
		},
		{
			name: "token wider than asked", env: dispatchEnv(), want: "::error::",
			setup: func(t *testing.T, r releaseDispatch) {
				goodApp(t, r)
				r.respond(t, "POST", "/app/installations/42/access_tokens", 201,
					`{"token":"`+installToken+`","permissions":{"contents":"write","actions":"write"},"repositories":[{"full_name":"example/deploy"}]}`)
			},
			calls: []string{
				"GET /repos/example/deploy/installation",
				"POST /app/installations/42/access_tokens",
				"DELETE /installation/token",
			},
		},
		{
			name: "token for another repository", env: dispatchEnv(), want: "::error::",
			setup: func(t *testing.T, r releaseDispatch) {
				goodApp(t, r)
				r.respond(t, "POST", "/app/installations/42/access_tokens", 201,
					`{"token":"`+installToken+`","permissions":{"contents":"write"},"repositories":[{"full_name":"example/other"}]}`)
			},
			calls: []string{
				"GET /repos/example/deploy/installation",
				"POST /app/installations/42/access_tokens",
				"DELETE /installation/token",
			},
		},
		{
			name: "revoke fails", env: dispatchEnv(), want: "not revoked",
			setup: func(t *testing.T, r releaseDispatch) {
				goodApp(t, r)
				r.respond(t, "DELETE", "/installation/token", 500, `{"message":"Server Error"}`)
			},
			calls: []string{
				"GET /repos/example/deploy/installation",
				"POST /app/installations/42/access_tokens",
				"POST /repos/example/deploy/dispatches",
				"DELETE /installation/token",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := newReleaseDispatch(t)
			if tt.setup != nil {
				tt.setup(t, r)
			}
			env := tt.env
			if tt.signFn {
				env["FAKE_SIGN_FAIL"] = "1"
			}
			out, ok, log := r.run(t, "dispatch", env)
			if ok {
				t.Fatalf("succeeded, want a failure:\n%s", out)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("output lacks %q:\n%s", tt.want, out)
			}
			if c := dispatchCalls(log); !slices.Equal(c, tt.calls) {
				t.Errorf("calls %v, want %v", c, tt.calls)
			}
			noSecretInArgv(t, log, installToken)
			if strings.Contains(out, installToken) && !strings.Contains(out, "::add-mask::"+installToken) {
				t.Errorf("the token is printed unmasked:\n%s", out)
			}
		})
	}
}

// TestReleaseDispatchRepoCase holds the repository's name to GitHub's
// rule, that case does not matter: a variable spelled otherwise than
// GitHub spells the repository still dispatches.
func TestReleaseDispatchRepoCase(t *testing.T) {
	t.Parallel()
	skipReleaseDispatch(t)
	r := newReleaseDispatch(t)
	r.respond(t, "GET", "/repos/Example/Deploy/installation", 200, `{"id":42}`)
	r.respond(t, "POST", "/app/installations/42/access_tokens", 201,
		`{"token":"`+installToken+`","permissions":{"contents":"write","metadata":"read"},"repositories":[{"full_name":"example/deploy"}]}`)
	r.respond(t, "POST", "/repos/Example/Deploy/dispatches", 204, "")
	r.respond(t, "DELETE", "/installation/token", 204, "")
	out, ok, log := r.run(t, "dispatch", dispatchEnv("RELEASE_DISPATCH_REPO", "Example/Deploy"))
	if !ok {
		t.Fatalf("failed:\n%s", out)
	}
	if c := dispatchCalls(log); len(c) != 4 || c[2] != "POST /repos/Example/Deploy/dispatches" || c[3] != "DELETE /installation/token" {
		t.Errorf("calls %v, want the dispatch sent and the token revoked", c)
	}
}

// TestReleaseDispatchWorkflow holds release-dispatch.yml to the issue's
// shape: it follows release's completed runs, reads nothing it is not
// given, runs the script's check unprivileged and its dispatch alone in
// the release-dispatch environment, and never interpolates the event's
// text into a shell.
func TestReleaseDispatchWorkflow(t *testing.T) {
	t.Parallel()
	src := read(t, ".github/workflows/release-dispatch.yml")
	var w struct {
		On struct {
			WorkflowRun struct {
				Workflows []string `yaml:"workflows"`
				Types     []string `yaml:"types"`
			} `yaml:"workflow_run"`
		} `yaml:"on"`
		Permissions map[string]string `yaml:"permissions"`
		Concurrency struct {
			Group  string `yaml:"group"`
			Cancel bool   `yaml:"cancel-in-progress"`
		} `yaml:"concurrency"`
		Jobs map[string]struct {
			Needs       string            `yaml:"needs"`
			If          string            `yaml:"if"`
			Environment string            `yaml:"environment"`
			Permissions map[string]string `yaml:"permissions"`
			Timeout     int               `yaml:"timeout-minutes"`
			Outputs     map[string]string `yaml:"outputs"`
			Steps       []struct {
				Uses string            `yaml:"uses"`
				Run  string            `yaml:"run"`
				Env  map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal([]byte(src), &w); err != nil {
		t.Fatalf("release-dispatch.yml: %v", err)
	}
	if !slices.Equal(w.On.WorkflowRun.Workflows, []string{"release"}) || !slices.Equal(w.On.WorkflowRun.Types, []string{"completed"}) {
		t.Errorf("on.workflow_run is %v %v, want workflows [release] types [completed]", w.On.WorkflowRun.Workflows, w.On.WorkflowRun.Types)
	}
	if w.Permissions == nil || len(w.Permissions) != 0 {
		t.Errorf("top-level permissions %v, want {}", w.Permissions)
	}
	if !strings.Contains(w.Concurrency.Group, "github.event.workflow_run.head_branch") || w.Concurrency.Cancel {
		t.Errorf("concurrency %+v, want a group per tag that cancels nothing", w.Concurrency)
	}
	check, dispatch := w.Jobs["check"], w.Jobs["dispatch"]
	if len(w.Jobs) != 2 {
		t.Errorf("jobs %d, want check and dispatch", len(w.Jobs))
	}
	if check.Environment != "" {
		t.Errorf("check runs in the environment %q: the secret is the dispatch's alone", check.Environment)
	}
	if dispatch.Environment != "release-dispatch" {
		t.Errorf("dispatch runs in %q, want release-dispatch", dispatch.Environment)
	}
	if dispatch.Needs != "check" || !strings.Contains(dispatch.If, "needs.check.outputs.tag") {
		t.Errorf("dispatch needs %v if %q, want it to wait for check and run only on its tag", dispatch.Needs, dispatch.If)
	}
	for name, job := range map[string]struct {
		perms map[string]string
		want  string
	}{"check": {check.Permissions, "read"}, "dispatch": {dispatch.Permissions, "read"}} {
		if len(job.perms) != 1 || job.perms["contents"] != job.want {
			t.Errorf("%s's permissions %v, want contents: read alone", name, job.perms)
		}
	}
	for name, timeout := range map[string]int{"check": check.Timeout, "dispatch": dispatch.Timeout} {
		if timeout <= 0 || timeout > 10 {
			t.Errorf("%s's timeout-minutes %d, want 1 to 10", name, timeout)
		}
	}
	ran := map[string]bool{}
	for name, job := range map[string][]struct {
		Uses string            `yaml:"uses"`
		Run  string            `yaml:"run"`
		Env  map[string]string `yaml:"env"`
	}{"check": check.Steps, "dispatch": dispatch.Steps} {
		for _, s := range job {
			if strings.Contains(s.Run, "${{") {
				t.Errorf("%s runs %q, which puts an expression in the shell; pass it in env", name, s.Run)
			}
			if strings.Contains(s.Run, "scripts/release-dispatch.sh") {
				ran[name] = true
				if want := "${{ github.event.workflow_run.path }}"; name == "check" && s.Env["RUN_PATH"] != want {
					t.Errorf("check gives RUN_PATH %q, want %q", s.Env["RUN_PATH"], want)
				}
				if mode := name; !strings.HasSuffix(strings.TrimSpace(s.Run), " "+mode) {
					t.Errorf("%s runs %q, want the script's %s", name, s.Run, mode)
				}
			}
			if key, has := s.Env["RELEASE_DISPATCH_APP_KEY"]; has && (name != "dispatch" || key != "${{ secrets.RELEASE_DISPATCH_APP_KEY }}") {
				t.Errorf("%s gives a step RELEASE_DISPATCH_APP_KEY %q, want the secret in dispatch alone", name, key)
			}
		}
	}
	if !ran["check"] || !ran["dispatch"] {
		t.Errorf("the script runs in %v, want check and dispatch", ran)
	}
	sc := bufio.NewScanner(strings.NewReader(src))
	for sc.Scan() {
		if strings.Contains(sc.Text(), "secrets.") && !strings.Contains(sc.Text(), "secrets.RELEASE_DISPATCH_APP_KEY") {
			t.Errorf("release-dispatch.yml reads another secret: %s", strings.TrimSpace(sc.Text()))
		}
	}
}
