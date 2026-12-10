package scripts_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/ariesworx/aries/internal/agentsetup"
)

// cloudAries is the wrapper both cloud harnesses install as aries.
const cloudAries = "cloud-aries.sh"

// TestCursorFilesMatchSetup holds the committed Cursor files to what
// `aries setup cursor --write` produces. The file carries the guard
// hooks exactly when CursorGuardHooksEnabled is set. That was held false
// while the cloud image pinned v0.10.0, which rejects guard
// --hook=cursor, so the fallback would deny every call in a repository
// that has .aries.yaml; the v0.11.0 pin accepts it (ar-n3c6rrf4).
func TestCursorFilesMatchSetup(t *testing.T) {
	t.Parallel()
	a := agentsetup.Agents["cursor"]
	var n int
	for _, tg := range a.Targets(false) {
		n++
		b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(tg.Path))) //nolint:gosec // a path from agentsetup, inside this repository
		if err != nil {
			t.Errorf("read %s: %v", tg.Path, err)
			continue
		}
		if !tg.Registered(b, agentsetup.DefaultEntry) {
			t.Errorf("%s is not what aries setup cursor writes", tg.Path)
		}
		again, res, err := tg.Apply(b, agentsetup.DefaultEntry)
		if err != nil || res != agentsetup.Unchanged || string(again) != string(b) {
			t.Errorf("%s: setup --write would change it (%s)\n%s", tg.Path, res, again)
		}
		if tg.Kind == agentsetup.KindHook {
			for _, want := range []string{"beforeShellExecution", "preToolUse", "guard --hook=cursor", `"failClosed": true`, `"matcher": "Write|Delete"`} {
				has := bytes.Contains(b, []byte(want))
				if has != agentsetup.CursorGuardHooksEnabled {
					t.Errorf("%s guard hook %q present=%v; CursorGuardHooksEnabled=%v\n%s", tg.Path, want, has, agentsetup.CursorGuardHooksEnabled, b)
				}
			}
		}
	}
	if n != 3 {
		t.Fatalf("cursor project targets: %d, want mcp, pointer and hook", n)
	}
}

// TestCloudEnvironmentPinsTheRelease holds the Grok install to v0.11.0,
// fetched from that tag rather than from main, and the environment file
// to the two scripts. v0.11.0 is the first release that reads
// ARIES_PRIVATE_KEY, which cloud-aries.sh exports, so the pin and the
// wrapper move together. A v0.11.0 client speaks protocol 13, which a
// v0.10.0 server refuses: the server is upgraded first.
func TestCloudEnvironmentPinsTheRelease(t *testing.T) {
	t.Parallel()
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`Status: (v\d+\.\d+\.\d+) is the current release`).Match(readme) {
		t.Fatal("README status line no longer names the current release")
	}
	install, err := os.ReadFile("cloud-agent-install.sh")
	if err != nil {
		t.Fatal(err)
	}
	text := string(install)
	const pinned = "v0.11.0"
	if !strings.Contains(text, "version="+pinned) {
		t.Errorf("cloud-agent-install.sh does not pin %s", pinned)
	}
	if strings.Contains(text, "/main/install.sh") {
		t.Error("cloud-agent-install.sh fetches install.sh from main")
	}
	if !strings.Contains(text, "raw.githubusercontent.com/ariesworx/aries/${version}/install.sh") {
		t.Error("cloud-agent-install.sh does not fetch install.sh from the pinned tag")
	}
	for _, bad := range []string{"BEGIN ", "AWX_ARIES_KEY_B64=", "PRIVATE"} {
		if strings.Contains(text, bad) {
			t.Errorf("cloud-agent-install.sh contains %q; the build must not see a key", bad)
		}
	}

	env, err := os.ReadFile("../.cursor/environment.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Install, Start string
		Snapshot       *string
	}
	if err := json.Unmarshal(env, &doc); err != nil {
		t.Fatalf("environment.json: %v", err)
	}
	// The image build runs install from the main checkout by path. Start
	// calls the helper that install placed in the image. When that helper
	// is not there yet, the line is a no-op and exits 0: the task
	// checkout does not exist when the dashboard start runs.
	const (
		installLine = "sh /agent/repos/aries/scripts/cloud-agent-install.sh"
		startLine   = "[ ! -x /usr/local/libexec/aries-cloud/start ] || /usr/local/libexec/aries-cloud/start"
	)
	if doc.Install != installLine {
		t.Errorf("install = %q, want %q", doc.Install, installLine)
	}
	if doc.Start != startLine {
		t.Errorf("start = %q, want %q", doc.Start, startLine)
	}
	if doc.Snapshot != nil {
		t.Error("environment.json names a snapshot; that base belongs to the dashboard environment")
	}
	if !strings.Contains(text, "aries-cloud/start") {
		t.Error("cloud-agent-install.sh does not install the boot helper into the image")
	}
	guide, err := os.ReadFile("../docs/agents.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(guide), installLine) || !strings.Contains(string(guide), startLine) {
		t.Error("docs/agents.md does not give the dashboard install and start lines")
	}
	cmd := exec.Command("sh", "-c", startLine) //nolint:gosec // the start line this test pins, with no secret in the environment
	cmd.Dir = t.TempDir()
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("start line with no helper installed: %v\n%s%s", err, out.String(), errb.String())
	}
}

// TestCloudAriesWrapper runs the shared wrapper against a stand-in
// aries: a missing key does not sign in as some other key, a bad value
// is refused without being repeated, and a good key is offered alone.
func TestCloudAriesWrapper(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the cloud wrapper is a POSIX shell script")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not on PATH")
	}
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not on PATH")
	}
	src, err := os.ReadFile(cloudAries)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "export ARIES_PRIVATE_KEY") {
		t.Fatal("cloud-aries.sh does not export ARIES_PRIVATE_KEY")
	}
	for _, bad := range []string{"export ARIES_KEY_FILE", "still writes the key file"} {
		if strings.Contains(string(src), bad) {
			t.Fatalf("cloud-aries.sh still contains %q: it hands the client the key in ARIES_PRIVATE_KEY and writes no key file", bad)
		}
	}

	fake := writeFakeAries(t)
	key, fp := newKey(t, t.TempDir())

	t.Run("unset", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		keyPath := filepath.Join(home, ".ssh", "aries_cloud")
		// A key file an earlier wrapper wrote must not be left behind.
		if err := os.MkdirAll(filepath.Dir(keyPath), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyPath, key, 0o600); err != nil {
			t.Fatal(err)
		}
		out, errb, status := runWrapper(t, home, fake, map[string]string{
			"CURSOR_AGENT":           "1",
			"CURSOR_CONVERSATION_ID": "bc-01234567-89ab-cdef-0123-456789abcdef",
		})
		if status != 0 {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		if !strings.Contains(errb, "AWX_ARIES_KEY_B64 is unset") {
			t.Errorf("stderr does not name the missing variable:\n%s", errb)
		}
		if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
			t.Errorf("stale key file still there: %v", err)
		}
		// Set and empty: a client under a harness refuses it rather than
		// offering ~/.ssh's default identities or ssh-agent's keys.
		if !strings.Contains(out, "keyfile=\n") || !strings.Contains(out, "privkey=empty\n") {
			t.Errorf("stdout:\n%s", out)
		}
		if !strings.Contains(out, "session=bc-01234567-89ab-cdef-0123-456789abcdef\n") {
			t.Errorf("session not taken from CURSOR_CONVERSATION_ID:\n%s", out)
		}
		assertCloudSession(t, home, "bc-01234567-89ab-cdef-0123-456789abcdef")
		if !strings.Contains(out, "harness=cursor\n") {
			t.Errorf("harness:\n%s", out)
		}
	})

	t.Run("keeps a session and a harness already set", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		out, _, status := runWrapper(t, home, fake, map[string]string{
			"ARIES_SESSION":          "keep-me",
			"ARIES_HARNESS":          "gemini",
			"CURSOR_AGENT":           "1",
			"CURSOR_CONVERSATION_ID": "bc-01234567-89ab-cdef-0123-456789abcdef",
		})
		if status != 0 || !strings.Contains(out, "session=keep-me\n") || !strings.Contains(out, "harness=gemini\n") {
			t.Fatalf("status %d\n%s", status, out)
		}
		// The file is the VM's conversation, not the subagent's session.
		assertCloudSession(t, home, "bc-01234567-89ab-cdef-0123-456789abcdef")
	})

	t.Run("refuses a conversation id that is not one token", func(t *testing.T) {
		t.Parallel()
		home := t.TempDir()
		out, _, status := runWrapper(t, home, fake, map[string]string{
			"CURSOR_CONVERSATION_ID": "bc-bad id",
		})
		if status != 0 || !strings.Contains(out, "session=\n") {
			t.Fatalf("status %d\n%s", status, out)
		}
		if _, err := os.Stat(filepath.Join(home, ".cache", "aries", "cloud-session")); !os.IsNotExist(err) {
			t.Errorf("invalid conversation id was recorded: %v", err)
		}
	})

	t.Run("good key", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64":         base64.StdEncoding.EncodeToString(key),
			"AWX_ARIES_KEY_FINGERPRINT": fp,
			"CURSOR_AGENT":              "1",
		}, "version")
		if status != 0 {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		if strings.Contains(errb, "BEGIN") || strings.Contains(errb, base64.StdEncoding.EncodeToString(key)[:20]) {
			t.Fatalf("stderr repeats the key:\n%s", errb)
		}
		if !strings.Contains(out, "keyfile=\n") || !strings.Contains(out, "privkey=set\n") || !strings.Contains(out, "fp="+fp+"\n") {
			t.Fatalf("stdout:\n%s", out)
		}
		assertNoKeyFiles(t, h)
		if !strings.Contains(out, "args=version\n") {
			t.Fatalf("args:\n%s", out)
		}
		if strings.Contains(cloudLog(t, h), "not base64") {
			t.Fatal("base64 input was described as a PEM")
		}
	})

	t.Run("pem text", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		// Leading whitespace, as a secret store may wrap the value.
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": " \n" + string(key) + "\n",
		})
		if status != 0 || !strings.Contains(out, "fp="+fp+"\n") {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		assertPEMNote(t, h, errb, string(key))
	})

	t.Run("garbage is not repeated", func(t *testing.T) {
		t.Parallel()
		const token = "NOTAKEYTOKEN"
		h := t.TempDir()
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": token,
		})
		if status == 0 || out != "" {
			t.Fatalf("ran aries anyway: status %d\n%s", status, out)
		}
		if strings.Contains(errb, token) {
			t.Fatalf("stderr repeats the value:\n%s", errb)
		}
		log := cloudLog(t, h)
		for _, text := range []string{errb, log} {
			if !strings.Contains(text, "base64") || !strings.Contains(text, "-----BEGIN") {
				t.Errorf("reason does not name the expected format:\n%s", text)
			}
			if strings.Contains(text, token) {
				t.Fatalf("reason repeats the value:\n%s", text)
			}
		}
		assertNoKeyFiles(t, h)
	})

	t.Run("fingerprint mismatch removes the file", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		_, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64":         base64.StdEncoding.EncodeToString(key),
			"AWX_ARIES_KEY_FINGERPRINT": "SHA256:not-the-key",
		})
		if status == 0 {
			t.Fatal("accepted a fingerprint that does not match")
		}
		if strings.Contains(errb, "BEGIN") || strings.Contains(errb, base64.StdEncoding.EncodeToString(key)[:12]) {
			t.Fatalf("stderr repeats the key:\n%s", errb)
		}
		if !strings.Contains(errb, fp) || !strings.Contains(errb, "SHA256:not-the-key") {
			t.Errorf("stderr:\n%s", errb)
		}
		assertNoKeyFiles(t, h)
	})

	t.Run("ARIES_PRIVATE_KEY set by the environment is passed on", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"ARIES_PRIVATE_KEY": string(key),
		}, "whoami")
		if status != 0 || !strings.Contains(out, "privkey=set\n") || !strings.Contains(out, "fp="+fp+"\n") {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		if strings.Contains(errb, "AWX_ARIES_KEY_B64 is unset") {
			t.Errorf("warned of a missing cloud key while ARIES_PRIVATE_KEY was set:\n%s", errb)
		}
	})

	t.Run("ARIES_PRIVATE_KEY and the cloud key", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"ARIES_PRIVATE_KEY": string(key),
			"AWX_ARIES_KEY_B64": base64.StdEncoding.EncodeToString(key),
		}, "whoami")
		if status == 0 || out != "" {
			t.Fatalf("ran aries: status %d\n%s", status, out)
		}
		if !strings.Contains(errb, "ARIES_PRIVATE_KEY") || !strings.Contains(errb, "AWX_ARIES_KEY_B64") {
			t.Errorf("stderr:\n%s", errb)
		}
		if strings.Contains(errb, "BEGIN") || strings.Contains(cloudLog(t, h), "BEGIN") {
			t.Fatal("the reason repeats the key")
		}
	})

	t.Run("both key variables", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"ARIES_KEY_FILE":    filepath.Join(h, "other"),
			"AWX_ARIES_KEY_B64": base64.StdEncoding.EncodeToString(key),
		})
		if status == 0 || out != "" {
			t.Fatalf("ran aries: status %d\n%s", status, out)
		}
		if !strings.Contains(errb, "ARIES_KEY_FILE") || !strings.Contains(errb, "AWX_ARIES_KEY_B64") {
			t.Errorf("stderr:\n%s", errb)
		}
		if strings.Contains(errb, "BEGIN") {
			t.Fatalf("stderr repeats the key:\n%s", errb)
		}
		if strings.Contains(cloudLog(t, h), "BEGIN") {
			t.Fatal("the log repeats the key")
		}
	})

	// A refused key must not fail the commands Claude Code's guard hook
	// and a version check run. Sign-in commands still refuse.
	for _, args := range [][]string{
		{"version"},
		{"--version"},
		{"guard"},
		{"guard", "--hook"},
		{"-C", t.TempDir(), "guard", "--hook"},
		{"--json", "guard", "--hook"},
		{"-C=" + t.TempDir(), "guard", "--check"},
	} {
		t.Run("refused key still runs "+strings.Join(args, " "), func(t *testing.T) {
			t.Parallel()
			h := t.TempDir()
			const token = "NOTAKEYTOKEN"
			out, errb, status := runWrapper(t, h, fake, map[string]string{
				"AWX_ARIES_KEY_B64": token,
			}, args...)
			if status != 0 {
				t.Fatalf("status %d\n%s\n%s", status, out, errb)
			}
			if !strings.Contains(out, "args="+strings.Join(args, " ")+"\n") {
				t.Fatalf("stdout:\n%s", out)
			}
			log := cloudLog(t, h)
			if !strings.Contains(errb, "AWX_ARIES_KEY_B64") || !strings.Contains(log, "AWX_ARIES_KEY_B64") {
				t.Fatalf("stderr:\n%s\nlog:\n%s", errb, log)
			}
			if strings.Contains(errb, token) || strings.Contains(log, token) {
				t.Fatalf("reason repeats the value\nstderr:\n%s\nlog:\n%s", errb, log)
			}
		})
	}

	t.Run("refused key still refuses whoami", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		out, _, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": "NOTAKEYTOKEN",
		}, "whoami")
		if status == 0 || out != "" {
			t.Fatalf("whoami ran: status %d\n%s", status, out)
		}
	})

	// A default identity in ~/.ssh must not be offered when the cloud
	// key variable is set, including when the value is refused.
	// version still runs, and it sees ARIES_PRIVATE_KEY set and empty,
	// which a client under a harness refuses. A write does not run.
	t.Run("refused key sets ARIES_PRIVATE_KEY empty and does not fall back", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		plantDefaultIdentity(t, h)
		const token = "NOTAKEYTOKEN"
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": token,
		}, "version")
		if status != 0 {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		if !strings.Contains(out, "keyfile=\n") || !strings.Contains(out, "privkey=empty\n") {
			t.Fatalf("stdout:\n%s", out)
		}
		if strings.Contains(out, "id_ed25519") || strings.Contains(errb, "id_ed25519") {
			t.Fatalf("fell back to the default identity\nstdout:\n%s\nstderr:\n%s", out, errb)
		}
		if strings.Contains(errb, token) || strings.Contains(cloudLog(t, h), token) {
			t.Fatal("the reason repeats the value")
		}
		if _, err := os.Stat(filepath.Join(h, ".ssh", "aries_cloud")); !os.IsNotExist(err) {
			t.Errorf("refused key file left behind: %v", err)
		}

		wrote, _, st := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": token,
		}, "comment", "x", "hello")
		if st == 0 || wrote != "" {
			t.Fatalf("write ran: status %d\n%s", st, wrote)
		}
	})

	t.Run("fingerprint ignores surrounding whitespace", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64":         base64.StdEncoding.EncodeToString(key),
			"AWX_ARIES_KEY_FINGERPRINT": "\n  " + fp + "\n",
		}, "version")
		if status != 0 || !strings.Contains(out, "fp="+fp+"\n") {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
	})

	t.Run("url-safe base64 and embedded newlines", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		enc := base64.URLEncoding.EncodeToString(key)
		var wrapped strings.Builder
		for i := 0; i < len(enc); i += 40 {
			end := i + 40
			if end > len(enc) {
				end = len(enc)
			}
			wrapped.WriteString(enc[i:end])
			wrapped.WriteByte('\n')
		}
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": wrapped.String(),
		}, "version")
		if status != 0 || !strings.Contains(out, "fp="+fp+"\n") {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
	})

	t.Run("one-line PEM", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		one := strings.ReplaceAll(string(key), "\n", "")
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": one,
		}, "version")
		if status != 0 || !strings.Contains(out, "fp="+fp+"\n") {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		assertPEMNote(t, h, errb, one)
	})

	t.Run("PEM with escaped newlines", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		escaped := strings.ReplaceAll(string(key), "\n", `\n`)
		out, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64": escaped,
		}, "version")
		if status != 0 || !strings.Contains(out, "fp="+fp+"\n") {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		assertPEMNote(t, h, errb, escaped)
	})

	t.Run("a key pasted into the fingerprint is not logged", func(t *testing.T) {
		t.Parallel()
		h := t.TempDir()
		pasted := base64.StdEncoding.EncodeToString(key)
		_, errb, status := runWrapper(t, h, fake, map[string]string{
			"AWX_ARIES_KEY_B64":         pasted,
			"AWX_ARIES_KEY_FINGERPRINT": pasted,
		})
		if status == 0 {
			t.Fatal("accepted the key text as a fingerprint")
		}
		log := cloudLog(t, h)
		if strings.Contains(errb, pasted[:24]) || strings.Contains(log, pasted[:24]) || strings.Contains(log, "BEGIN") {
			t.Fatalf("reason repeats the key\nstderr:\n%s\nlog:\n%s", errb, log)
		}
		if !strings.Contains(log, fp) || !strings.Contains(log, "not a SHA256: fingerprint") {
			t.Fatalf("log:\n%s", log)
		}
	})
}

// TestCloudAgentStartNeedsNoCheckout is the boot helper. The dashboard
// runs it before the task checkout exists, so it must not read
// scripts/ from the working directory. A missing wrapper is a no-op.
// A refused key is reported once and the helper still exits 0.
func TestCloudAgentStartNeedsNoCheckout(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the cloud wrapper is a POSIX shell script")
	}
	start, err := os.ReadFile("cloud-agent-start.sh")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("missing wrapper", func(t *testing.T) {
		t.Parallel()
		work := t.TempDir()
		out, errb, err := runStart(t, work, start, map[string]string{
			"ARIES_CLOUD_WRAPPER": filepath.Join(t.TempDir(), "missing"),
		})
		if err != nil {
			t.Fatalf("start: %v\n%s\n%s", err, out, errb)
		}
		if out != "" || errb != "" {
			t.Fatalf("no-op printed something\nstdout:\n%s\nstderr:\n%s", out, errb)
		}
		if _, err := os.Stat(filepath.Join(work, ".aries.yaml")); !os.IsNotExist(err) {
			t.Errorf("start wrote .aries.yaml outside a checkout: %v", err)
		}
		if _, err := os.Stat(filepath.Join(work, "scripts")); !os.IsNotExist(err) {
			t.Errorf("start required a checkout: %v", err)
		}
	})

	t.Run("refused key with no checkout", func(t *testing.T) {
		t.Parallel()
		work := t.TempDir()
		home := t.TempDir()
		wrap, err := os.ReadFile(cloudAries)
		if err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(t.TempDir(), "aries")
		if err := os.WriteFile(bin, wrap, 0o750); err != nil { //nolint:gosec // an executable script
			t.Fatal(err)
		}
		const token = "NOTAKEYTOKEN"
		out, errb, err := runStart(t, work, start, map[string]string{
			"HOME":                home,
			"ARIES_CLOUD_WRAPPER": bin,
			"AWX_ARIES_KEY_B64":   token,
		})
		if err != nil {
			t.Fatalf("start: %v\n%s\n%s", err, out, errb)
		}
		if !strings.Contains(errb, "AWX_ARIES_KEY_B64") {
			t.Fatalf("stderr:\n%s", errb)
		}
		if strings.Contains(errb, "not in this checkout") || strings.Contains(out, "not in this checkout") {
			t.Fatalf("start still depends on the checkout\nstdout:\n%s\nstderr:\n%s", out, errb)
		}
		if strings.Contains(errb, token) || strings.Contains(out, token) {
			t.Fatal("boot output repeats the key")
		}
		if _, err := os.Stat(filepath.Join(work, ".aries.yaml")); !os.IsNotExist(err) {
			t.Errorf("start wrote .aries.yaml outside a checkout: %v", err)
		}
	})
}

// TestCloudAriesProjectDir is the wrapper's -C when the process was
// started above the repository, as the cloud MCP server is (cwd
// /agent, repository at /agent/repos/aries).
func TestCloudAriesProjectDir(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the cloud wrapper is a POSIX shell script")
	}
	fake := writeFakeAries(t)

	// project empty means the wrapper must not add -C and must not log a choice.
	assertProject := func(t *testing.T, cwd, home string, extra map[string]string, args []string, project string) {
		t.Helper()
		out, errb, status := runWrapperAt(t, cwd, home, fake, extra, args...)
		if status != 0 {
			t.Fatalf("status %d\n%s\n%s", status, out, errb)
		}
		line := "args=" + strings.Join(args, " ") + "\n"
		if project != "" {
			line = "args=-C " + project + " " + strings.Join(args, " ") + "\n"
		}
		if !strings.Contains(out, line) {
			t.Fatalf("stdout:\n%s\nwant a line %q", out, strings.TrimSuffix(line, "\n"))
		}
		log := cloudLog(t, home)
		if project == "" {
			if strings.Contains(log, "project dir ") {
				t.Fatalf("log names a project dir:\n%s", log)
			}
		} else if !strings.Contains(log, "project dir "+project+"\n") {
			t.Fatalf("log:\n%s", log)
		}
		if _, err := os.Stat(filepath.Join(cwd, ".aries.yaml")); !os.IsNotExist(err) {
			t.Errorf(".aries.yaml in the working directory, outside the checkout: %v", err)
		}
	}

	t.Run("one match", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "aries")
		writeConfig(t, proj, "project: one\n")
		assertProject(t, root, home, nil, []string{"mcp"}, proj)
	})

	t.Run("one match whose name has a space", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "my repo")
		writeConfig(t, proj, "project: space\n")
		assertProject(t, root, home, nil, []string{"mcp"}, proj)
	})

	t.Run("zero matches", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		if err := os.MkdirAll(filepath.Join(root, "repos", "empty"), 0o750); err != nil {
			t.Fatal(err)
		}
		// A missing share file must not become a match. The path is
		// absolute so this does not depend on the image's copy.
		assertProject(t, root, home, map[string]string{"ARIES_CLIENT_YAML": filepath.Join(root, "no-such.yaml")}, []string{"mcp"}, "")
	})

	t.Run("no repos directory", func(t *testing.T) {
		t.Parallel()
		assertProject(t, t.TempDir(), t.TempDir(), nil, []string{"mcp"}, "")
	})

	t.Run("several matches", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		writeConfig(t, filepath.Join(root, "repos", "a"), "project: a\n")
		writeConfig(t, filepath.Join(root, "repos", "b"), "project: b\n")
		assertProject(t, root, home, nil, []string{"mcp"}, "")
	})

	t.Run("ARIES_PROJECT_DIR", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		writeConfig(t, filepath.Join(root, "repos", "aries"), "project: one\n")
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.MkdirAll(elsewhere, 0o750); err != nil {
			t.Fatal(err)
		}
		assertProject(t, root, home, map[string]string{"ARIES_PROJECT_DIR": elsewhere}, []string{"mcp"}, elsewhere)
	})

	t.Run("empty ARIES_PROJECT_DIR falls through", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "aries")
		writeConfig(t, proj, "project: one\n")
		assertProject(t, root, home, map[string]string{"ARIES_PROJECT_DIR": ""}, []string{"mcp"}, proj)
	})

	t.Run("-C is left alone", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		writeConfig(t, filepath.Join(root, "repos", "aries"), "project: one\n")
		explicit := t.TempDir()
		assertProject(t, root, home, map[string]string{"ARIES_PROJECT_DIR": filepath.Join(root, "repos", "aries")}, []string{"-C", explicit, "mcp"}, "")
		out, _, status := runWrapperAt(t, root, home, fake, nil, "-C="+explicit, "guard")
		if status != 0 || !strings.Contains(out, "args=-C="+explicit+" guard\n") {
			t.Fatalf("status %d\n%s", status, out)
		}
		if strings.Contains(out, root+string(filepath.Separator)+"repos") {
			t.Fatalf("-C= was replaced:\n%s", out)
		}
	})

	t.Run("config above the working directory", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "aries")
		sub := filepath.Join(proj, "sub")
		writeConfig(t, proj, "project: one\n")
		if err := os.MkdirAll(sub, 0o750); err != nil {
			t.Fatal(err)
		}
		assertProject(t, sub, home, nil, []string{"mcp"}, "")
	})

	t.Run("share file is copied into the one checkout", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "aries")
		if err := os.MkdirAll(proj, 0o750); err != nil {
			t.Fatal(err)
		}
		share := filepath.Join(t.TempDir(), "client.yaml")
		const body = "project: from-share\n"
		if err := os.WriteFile(share, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		assertProject(t, root, home, map[string]string{"ARIES_CLIENT_YAML": share}, []string{"mcp"}, proj)
		got, err := os.ReadFile(filepath.Join(proj, ".aries.yaml")) //nolint:gosec // the test's checkout
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != body {
			t.Fatalf("checkout config = %q, want %q", got, body)
		}
		if strings.Contains(cloudLog(t, home), "from-share") {
			t.Fatal("the log quotes the client config")
		}
	})

	t.Run("share file is not copied when several checkouts exist", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		for _, name := range []string{"a", "b"} {
			if err := os.MkdirAll(filepath.Join(root, "repos", name), 0o750); err != nil {
				t.Fatal(err)
			}
		}
		share := filepath.Join(t.TempDir(), "client.yaml")
		if err := os.WriteFile(share, []byte("project: from-share\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertProject(t, root, home, map[string]string{"ARIES_CLIENT_YAML": share}, []string{"mcp"}, "")
		for _, name := range []string{"a", "b"} {
			if _, err := os.Stat(filepath.Join(root, "repos", name, ".aries.yaml")); !os.IsNotExist(err) {
				t.Errorf("repos/%s/.aries.yaml: %v", name, err)
			}
		}
	})

	t.Run("one yaml among several checkouts", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "a")
		writeConfig(t, proj, "project: a\n")
		if err := os.MkdirAll(filepath.Join(root, "repos", "b"), 0o750); err != nil {
			t.Fatal(err)
		}
		share := filepath.Join(t.TempDir(), "client.yaml")
		if err := os.WriteFile(share, []byte("project: from-share\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertProject(t, root, home, map[string]string{"ARIES_CLIENT_YAML": share}, []string{"mcp"}, proj)
		if _, err := os.Stat(filepath.Join(root, "repos", "b", ".aries.yaml")); !os.IsNotExist(err) {
			t.Errorf("copied into the other checkout: %v", err)
		}
	})

	t.Run("existing config and a symbolic link are left alone", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "aries")
		writeConfig(t, proj, "keep\n")
		share := filepath.Join(t.TempDir(), "client.yaml")
		if err := os.WriteFile(share, []byte("replace\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		assertProject(t, root, home, map[string]string{"ARIES_CLIENT_YAML": share}, []string{"mcp"}, proj)
		got, err := os.ReadFile(filepath.Join(proj, ".aries.yaml")) //nolint:gosec // the test's checkout
		if err != nil || string(got) != "keep\n" {
			t.Fatalf("config = %q, %v", got, err)
		}

		linkRoot, linkHome := t.TempDir(), t.TempDir()
		linkProj := filepath.Join(linkRoot, "repos", "aries")
		if err := os.MkdirAll(linkProj, 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(linkProj, "real.yaml"), []byte("keep\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.yaml", filepath.Join(linkProj, ".aries.yaml")); err != nil {
			t.Fatal(err)
		}
		assertProject(t, linkRoot, linkHome, map[string]string{"ARIES_CLIENT_YAML": share}, []string{"mcp"}, linkProj)
		got, err = os.ReadFile(filepath.Join(linkProj, "real.yaml")) //nolint:gosec // the test's checkout
		if err != nil || string(got) != "keep\n" {
			t.Fatalf("symlink target = %q, %v", got, err)
		}
	})

	t.Run("-C does not copy the share file", func(t *testing.T) {
		t.Parallel()
		root, home := t.TempDir(), t.TempDir()
		proj := filepath.Join(root, "repos", "aries")
		if err := os.MkdirAll(proj, 0o750); err != nil {
			t.Fatal(err)
		}
		share := filepath.Join(t.TempDir(), "client.yaml")
		if err := os.WriteFile(share, []byte("project: from-share\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		explicit := t.TempDir()
		assertProject(t, root, home, map[string]string{"ARIES_CLIENT_YAML": share}, []string{"-C", explicit, "mcp"}, "")
		if _, err := os.Stat(filepath.Join(proj, ".aries.yaml")); !os.IsNotExist(err) {
			t.Errorf("copied despite -C: %v", err)
		}
	})
}

// TestCloudAgentInstallIsIdempotent runs the image-build install twice
// from a checkout that is not the working directory. The client download
// is replaced by ARIES_CLOUD_CLIENT so the test does not use the network.
func TestCloudAgentInstallIsIdempotent(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("the cloud install is a POSIX shell script")
	}
	checkout := t.TempDir()
	scripts := filepath.Join(checkout, "scripts")
	if err := os.MkdirAll(scripts, 0o750); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cloud-agent-install.sh", "cloud-agent-start.sh", cloudAries} {
		b, err := os.ReadFile(name) //nolint:gosec // a script name from this test, inside the repository
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(scripts, name), b, 0o750); err != nil { //nolint:gosec // an executable script
			t.Fatal(err)
		}
	}
	client := filepath.Join(t.TempDir(), "client")
	clientBody := []byte("#!/bin/sh\necho client\n")
	if err := os.WriteFile(client, clientBody, 0o750); err != nil { //nolint:gosec // an executable stand-in
		t.Fatal(err)
	}
	prefix := filepath.Join(t.TempDir(), "prefix")
	bin := t.TempDir()
	for _, name := range []string{"curl", "sudo"} {
		body := "#!/bin/sh\necho " + name + "-called >&2\nexit 1\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o750); err != nil { //nolint:gosec // an executable stand-in
			t.Fatal(err)
		}
	}
	run := func() (string, string, error) {
		t.Helper()
		cmd := exec.Command("sh", filepath.Join(scripts, "cloud-agent-install.sh")) //nolint:gosec // the repository's script, copied into the test's directory
		cmd.Dir = t.TempDir()
		cmd.Env = []string{
			"PATH=" + bin + ":/usr/bin:/bin",
			"HOME=" + t.TempDir(),
			"ARIES_CLOUD_PREFIX=" + prefix,
			"ARIES_CLOUD_CLIENT=" + client,
		}
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		err := cmd.Run()
		return out.String(), errb.String(), err
	}
	out, errb, err := run()
	if err != nil {
		t.Fatalf("install: %v\n%s\n%s", err, out, errb)
	}
	out2, errb2, err := run()
	if err != nil {
		t.Fatalf("second install: %v\n%s\n%s", err, out2, errb2)
	}
	if strings.Contains(errb+errb2, "curl-called") || strings.Contains(errb+errb2, "sudo-called") {
		t.Fatalf("install used the network or sudo\n%s\n%s", errb, errb2)
	}
	wantWrap, err := os.ReadFile(filepath.Join(scripts, cloudAries)) //nolint:gosec // the test's copy of the repository's script
	if err != nil {
		t.Fatal(err)
	}
	wantStart, err := os.ReadFile(filepath.Join(scripts, "cloud-agent-start.sh")) //nolint:gosec // the test's copy of the repository's script
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want []byte
	}{
		{filepath.Join(prefix, "bin", "aries"), wantWrap},
		{filepath.Join(prefix, "libexec", "aries-cloud", "start"), wantStart},
		{filepath.Join(prefix, "libexec", "aries"), clientBody},
	} {
		got, err := os.ReadFile(c.path) //nolint:gosec // a path under the test's prefix
		if err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		if string(got) != string(c.want) {
			t.Fatalf("%s is not the file install was given", c.path)
		}
		info, err := os.Stat(c.path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o111 == 0 {
			t.Errorf("%s mode %o, want executable", c.path, info.Mode().Perm())
		}
	}

	work, home := t.TempDir(), t.TempDir()
	cmd := exec.Command(filepath.Join(prefix, "libexec", "aries-cloud", "start")) //nolint:gosec // the helper the test just installed
	cmd.Dir = work
	const token = "NOTAKEYTOKEN"
	cmd.Env = []string{
		"PATH=" + bin + ":/usr/bin:/bin",
		"HOME=" + home,
		"ARIES_CLOUD_WRAPPER=" + filepath.Join(prefix, "bin", "aries"),
		"AWX_ARIES_KEY_B64=" + token,
	}
	var sout, serr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &sout, &serr
	if err := cmd.Run(); err != nil {
		t.Fatalf("installed start, no checkout: %v\n%s\n%s", err, sout.String(), serr.String())
	}
	if !strings.Contains(serr.String(), "AWX_ARIES_KEY_B64") {
		t.Fatalf("stderr:\n%s", serr.String())
	}
	if strings.Contains(serr.String(), token) || strings.Contains(sout.String(), token) {
		t.Fatal("installed start repeats the key")
	}
	if _, err := os.Stat(filepath.Join(work, ".aries.yaml")); !os.IsNotExist(err) {
		t.Errorf("installed start wrote .aries.yaml: %v", err)
	}
}

// assertPEMNote checks that a raw PEM was accepted and the log tells
// the operator to switch to base64, without quoting the key.
func assertPEMNote(t *testing.T, home, errb, secret string) {
	t.Helper()
	log := cloudLog(t, home)
	const note = "is a PEM, not base64"
	if !strings.Contains(errb, note) || !strings.Contains(log, note) || !strings.Contains(log, "base64 -w0") {
		t.Fatalf("missing the base64 recommendation\nstderr:\n%s\nlog:\n%s", errb, log)
	}
	chunk := keyMaterial(secret)
	if chunk != "" && (strings.Contains(errb, chunk) || strings.Contains(log, chunk)) {
		t.Fatal("the note repeats key bytes")
	}
}

// keyMaterial is 24 characters of the PEM body, headers removed.
func keyMaterial(secret string) string {
	s := strings.ReplaceAll(secret, `\n`, "")
	s = strings.ReplaceAll(s, "\n", "")
	const begin = "-----BEGIN OPENSSH PRIVATE KEY-----"
	const end = "-----END OPENSSH PRIVATE KEY-----"
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, begin), end))
	if len(s) < 24 {
		return ""
	}
	return s[:24]
}

// cloudLog is the wrapper's reason file.
func cloudLog(t *testing.T, home string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, ".cache", "aries", "cloud-key.log")) //nolint:gosec // the test's home
	if err != nil {
		t.Fatalf("cloud-key.log: %v", err)
	}
	info, err := os.Stat(filepath.Join(home, ".cache", "aries", "cloud-key.log"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("cloud-key.log mode %o, want 600", info.Mode().Perm())
	}
	return string(b)
}

// assertNoKeyFiles fails if the wrapper left anything in ~/.ssh: the
// key reaches the client in ARIES_PRIVATE_KEY alone, and the file it
// checks the key in is removed.
func assertNoKeyFiles(t *testing.T, home string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(home, ".ssh"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("~/.ssh/%s left behind", e.Name())
	}
}

// assertCloudSession checks the conversation file the wrapper records
// for the MCP server: one line, mode 0600, in a directory of mode 0700.
func assertCloudSession(t *testing.T, home, id string) {
	t.Helper()
	dir := filepath.Join(home, ".cache", "aries")
	path := filepath.Join(dir, "cloud-session")
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("cloud session file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("cloud session mode = %o, want 0600", fi.Mode().Perm())
	}
	df, err := os.Stat(dir)
	if err != nil || df.Mode().Perm() != 0o700 {
		t.Errorf("cache directory mode = %v, %v, want 0700", df.Mode(), err)
	}
	b, err := os.ReadFile(path) //nolint:gosec // the test's home
	if err != nil || string(b) != id+"\n" {
		t.Errorf("cloud session = %q, %v, want %s", b, err, id)
	}
}

// writeFakeAries is a stand-in binary that prints the identity the
// wrapper handed it and nothing of a key: whether ARIES_PRIVATE_KEY is
// unset, empty or set, and the fingerprint of the key it holds.
func writeFakeAries(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "aries")
	const body = "#!/bin/sh\n" +
		"printf 'session=%s\\n' \"${ARIES_SESSION-}\"\n" +
		"printf 'harness=%s\\n' \"${ARIES_HARNESS-}\"\n" +
		"printf 'keyfile=%s\\n' \"${ARIES_KEY_FILE-}\"\n" +
		"if [ -z \"${ARIES_PRIVATE_KEY+x}\" ]; then\n" +
		"  printf 'privkey=unset\\n'\n" +
		"elif [ -z \"$ARIES_PRIVATE_KEY\" ]; then\n" +
		"  printf 'privkey=empty\\n'\n" +
		"else\n" +
		"  printf 'privkey=set\\n'\n" +
		"  k=$(mktemp \"$HOME/fake-key.XXXXXX\")\n" +
		"  printf '%s\\n' \"$ARIES_PRIVATE_KEY\" > \"$k\"\n" +
		"  ssh-keygen -lf \"$k\" | awk '{print \"fp=\" $2}'\n" +
		"  rm -f \"$k\"\n" +
		"fi\n" +
		"printf 'args=%s\\n' \"$*\"\n"
	if err := os.WriteFile(path, []byte(body), 0o750); err != nil { //nolint:gosec // an executable stand-in
		t.Fatal(err)
	}
	return path
}

// newKey writes a throwaway ed25519 key and returns its PEM and fingerprint.
func newKey(t *testing.T, dir string) ([]byte, string) {
	t.Helper()
	path := filepath.Join(dir, "throwaway")
	cmd := exec.Command("ssh-keygen", "-t", "ed25519", "-N", "", "-f", path, "-C", "test") //nolint:gosec // ssh-keygen, with a path in the test's directory
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pem, err := os.ReadFile(path) //nolint:gosec // the key the test just wrote
	if err != nil {
		t.Fatal(err)
	}
	lf := exec.Command("ssh-keygen", "-lf", path) //nolint:gosec // ssh-keygen, with a path in the test's directory
	out, err := lf.Output()
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 || !strings.HasPrefix(fields[1], "SHA256:") {
		t.Fatalf("ssh-keygen -lf: %q", out)
	}
	_ = os.Remove(path)
	_ = os.Remove(path + ".pub")
	return pem, fields[1]
}

// writeConfig writes .aries.yaml in dir.
func writeConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".aries.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// plantDefaultIdentity is a stand-in for ~/.ssh/id_ed25519, the key a
// cloud image must not offer.
func plantDefaultIdentity(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "id_ed25519"), []byte("not a cloud key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// runStart runs the boot helper from dir. The environment is only PATH,
// HOME and extra: the parent process may hold secrets.
func runStart(t *testing.T, dir string, script []byte, extra map[string]string) (stdout, stderr string, err error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "start")
	if err := os.WriteFile(path, script, 0o750); err != nil { //nolint:gosec // an executable script
		t.Fatal(err)
	}
	cmd := exec.Command(path) //nolint:gosec // the test's copy of the repository's script
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	if _, ok := extra["HOME"]; !ok {
		cmd.Env = append(cmd.Env, "HOME="+t.TempDir())
	}
	for k, v := range extra {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	return out.String(), errb.String(), err
}

// runWrapper runs the wrapper with a clean environment. The parent
// process may hold secrets; none of them are passed on.
func runWrapper(t *testing.T, home, fake string, extra map[string]string, args ...string) (stdout, stderr string, status int) {
	t.Helper()
	return runWrapperAt(t, "", home, fake, extra, args...)
}

// runWrapperAt is runWrapper with the working directory set.
func runWrapperAt(t *testing.T, dir, home, fake string, extra map[string]string, args ...string) (stdout, stderr string, status int) {
	t.Helper()
	script, err := filepath.Abs(cloudAries)
	if err != nil {
		t.Fatal(err)
	}
	argv := append([]string{script}, args...)
	cmd := exec.Command("sh", argv...) //nolint:gosec // the repository's script and the test's arguments
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"ARIES_BIN=" + fake,
	}
	for k, v := range extra {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return out.String(), errb.String(), ee.ExitCode()
	}
	if err != nil {
		t.Fatalf("run wrapper: %v", err)
	}
	return out.String(), errb.String(), 0
}
