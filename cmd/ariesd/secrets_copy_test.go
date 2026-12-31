package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// secretVolume lays files out as kubelet lays out a Secret volume: each
// file in a timestamped directory, `..data` a link to it, and each name
// at the top a link through `..data`. It returns the volume's directory.
func secretVolume(t *testing.T, files map[string]string) string {
	t.Helper()
	vol := t.TempDir()
	ts := filepath.Join(vol, "..2026_12_31_10_00_00.000000001")
	if err := os.Mkdir(ts, 0o755); err != nil { //nolint:gosec // kubelet's mode for a Secret volume's directory
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(ts, name), []byte(body), 0o440); err != nil { //nolint:gosec // a Secret's file under fsGroup, the mode the copy exists for
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Base(ts), filepath.Join(vol, "..data")); err != nil {
		t.Fatal(err)
	}
	for name := range files {
		if err := os.Symlink(filepath.Join("..data", name), filepath.Join(vol, name)); err != nil {
			t.Fatal(err)
		}
	}
	return vol
}

func runSecrets(args ...string) (string, string, error) {
	var out, errOut bytes.Buffer
	err := secretsCmd(context.Background(), adminEnv{stdout: &out, stderr: &errOut, getenv: func(string) string { return "" }}, args)
	return out.String(), errOut.String(), err
}

const (
	tlsKeyBody   = "-----BEGIN EC PRIVATE KEY-----\ninvented-key-7f3a9c\n-----END EC PRIVATE KEY-----\n" //nolint:gosec // invented, the test greps for it
	tlsCertBody  = "-----BEGIN CERTIFICATE-----\ninvented-cert-1b2c\n-----END CERTIFICATE-----\n"
	standInBody  = "invented-stand-in-key-0e9d8c7b6a5f4e3d2c1b0a99"
	copiedSuffix = "copied"
)

func TestSecretsCopy(t *testing.T) {
	t.Parallel()
	tls := secretVolume(t, map[string]string{"tls.crt": tlsCertBody, "tls.key": tlsKeyBody})
	key := secretVolume(t, map[string]string{"principals.key": standInBody})
	to := filepath.Join(t.TempDir(), "secrets")
	out, errOut, err := runSecrets("copy", "--to", to,
		filepath.Join(tls, "tls.crt"), filepath.Join(tls, "tls.key"), filepath.Join(key, "principals.key"))
	if err != nil {
		t.Fatalf("copy: %v", err)
	}
	fi, err := os.Lstat(to)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.IsDir() || fi.Mode().Perm() != 0o700 {
		t.Errorf("%s: mode %v, want a directory 0700", to, fi.Mode())
	}
	for name, body := range map[string]string{"tls.crt": tlsCertBody, "tls.key": tlsKeyBody, "principals.key": standInBody} {
		p := filepath.Join(to, name)
		// A link through ..data, as in a Secret volume, to a regular
		// file 0600, as ariesd's checks read it.
		if target, err := os.Readlink(p); err != nil || target != filepath.Join("..data", name) {
			t.Errorf("%s: link to %q (%v), want ..data/%s", p, target, err, name)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, want a regular file 0600", p, fi.Mode())
		}
		got, err := os.ReadFile(p) //nolint:gosec // the test's own temporary file
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != body {
			t.Errorf("%s holds %q, want %q", p, got, body)
		}
		if !strings.Contains(out, copiedSuffix+" "+p) {
			t.Errorf("output does not name %s:\n%s", p, out)
		}
	}
	for _, secret := range []string{tlsKeyBody, standInBody, "invented-key-7f3a9c"} {
		if strings.Contains(out+errOut, secret) {
			t.Errorf("output holds a secret's text:\n%s%s", out, errOut)
		}
	}
	entries, err := os.ReadDir(to)
	if err != nil {
		t.Fatal(err)
	}
	// The three links, ..data and one pass directory: no temporary
	// file and no earlier pass left.
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(entries) != 5 {
		t.Errorf("%s holds %q, want the three names, ..data and one pass directory", to, names)
	}
}

// TestSecretsCopyRerun is an init container run again in the same pod,
// whose emptyDir outlives it, after kubelet updated the Secret: the copy
// replaces what the last run wrote.
func TestSecretsCopyRerun(t *testing.T) {
	t.Parallel()
	to := filepath.Join(t.TempDir(), "secrets")
	first := secretVolume(t, map[string]string{"tls.key": "first"})
	if _, _, err := runSecrets("copy", "--to", to, filepath.Join(first, "tls.key")); err != nil {
		t.Fatal(err)
	}
	second := secretVolume(t, map[string]string{"tls.key": "second"})
	if _, _, err := runSecrets("copy", "--to", to, filepath.Join(second, "tls.key")); err != nil {
		t.Fatalf("second run: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(to, "tls.key")) //nolint:gosec // the test's own temporary file
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "second" {
		t.Errorf("after a rerun tls.key holds %q, want %q", got, "second")
	}
}

// A run beside copies of the same sources (the sidecar after the init
// container, or either after a restart in the same pod) writes no pass,
// which ariesd would read as a renewal.
func TestSecretsCopyRerunSameWritesNothing(t *testing.T) {
	t.Parallel()
	to := filepath.Join(t.TempDir(), "secrets")
	vol := secretVolume(t, map[string]string{"tls.crt": "c", "tls.key": "k"})
	srcs := []string{filepath.Join(vol, "tls.crt"), filepath.Join(vol, "tls.key")}
	if _, _, err := runSecrets(append([]string{"copy", "--to", to}, srcs...)...); err != nil {
		t.Fatal(err)
	}
	before, err := os.Readlink(filepath.Join(to, "..data"))
	if err != nil {
		t.Fatal(err)
	}
	out, _, err := runSecrets(append([]string{"copy", "--to", to}, srcs...)...)
	if err != nil {
		t.Fatal(err)
	}
	after, err := os.Readlink(filepath.Join(to, "..data"))
	if err != nil {
		t.Fatal(err)
	}
	if before != after || out != "" {
		t.Errorf("a rerun on the same sources made a pass (..data %s, then %s) and printed %q", before, after, out)
	}
}

// One pass before the current one is kept, for a reader that went
// through ..data just before the swap; none older.
func TestSecretsCopyKeepsOnePreviousPass(t *testing.T) {
	t.Parallel()
	to := filepath.Join(t.TempDir(), "secrets")
	var gens []string
	for i, body := range []string{"one", "two", "three"} {
		vol := secretVolume(t, map[string]string{"tls.key": body})
		if _, _, err := runSecrets("copy", "--to", to, filepath.Join(vol, "tls.key")); err != nil {
			t.Fatalf("copy %d: %v", i, err)
		}
		gen, err := os.Readlink(filepath.Join(to, "..data"))
		if err != nil {
			t.Fatal(err)
		}
		gens = append(gens, gen)
	}
	for i, want := range []bool{false, true, true} {
		_, err := os.Stat(filepath.Join(to, gens[i]))
		if got := err == nil; got != want {
			t.Errorf("pass %d (%s) there %v, want %v", i+1, gens[i], got, want)
		}
	}
}

func TestSecretsCopyRefuses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(t *testing.T) (to string, srcs []string)
		usage bool
		want  string
	}{
		{
			name: "a link out of the volume",
			setup: func(t *testing.T) (string, []string) {
				vol := t.TempDir()
				outside := filepath.Join(t.TempDir(), "elsewhere")
				if err := os.WriteFile(outside, []byte("not the volume's"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, filepath.Join(vol, "tls.key")); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(vol, "tls.key")}
			},
			want: "outside",
		},
		{
			name: "a relative link up out of the volume",
			setup: func(t *testing.T) (string, []string) {
				parent := t.TempDir()
				vol := filepath.Join(parent, "vol")
				if err := os.Mkdir(vol, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(parent, "x"), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("../x", filepath.Join(vol, "tls.key")); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(vol, "tls.key")}
			},
			want: "outside",
		},
		{
			name: "a directory",
			setup: func(t *testing.T) (string, []string) {
				vol := t.TempDir()
				if err := os.Mkdir(filepath.Join(vol, "tls.key"), 0o700); err != nil {
					t.Fatal(err)
				}
				return filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(vol, "tls.key")}
			},
			want: "not a regular file",
		},
		{
			name: "a missing file",
			setup: func(t *testing.T) (string, []string) {
				return filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(t.TempDir(), "tls.key")}
			},
			want: "does not exist",
		},
		{
			name: "a file too large",
			setup: func(t *testing.T) (string, []string) {
				vol := secretVolume(t, map[string]string{"big": strings.Repeat("x", maxSecretFile+1)})
				return filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(vol, "big")}
			},
			want: "at most",
		},
		{
			name: "a destination others may enter",
			setup: func(t *testing.T) (string, []string) {
				to := filepath.Join(t.TempDir(), "secrets")
				if err := os.Mkdir(to, 0o755); err != nil { //nolint:gosec // the mode the copy refuses
					t.Fatal(err)
				}
				if err := os.Chmod(to, 0o755); err != nil { //nolint:gosec // past the umask
					t.Fatal(err)
				}
				vol := secretVolume(t, map[string]string{"tls.key": "k"})
				return to, []string{filepath.Join(vol, "tls.key")}
			},
			want: "0700",
		},
		{
			name: "a destination that is a link",
			setup: func(t *testing.T) (string, []string) {
				target := t.TempDir()
				to := filepath.Join(t.TempDir(), "secrets")
				if err := os.Symlink(target, to); err != nil {
					t.Fatal(err)
				}
				vol := secretVolume(t, map[string]string{"tls.key": "k"})
				return to, []string{filepath.Join(vol, "tls.key")}
			},
			want: "not a directory",
		},
		{
			name: "a destination whose parent is missing",
			setup: func(t *testing.T) (string, []string) {
				vol := secretVolume(t, map[string]string{"tls.key": "k"})
				return filepath.Join(t.TempDir(), "no", "secrets"), []string{filepath.Join(vol, "tls.key")}
			},
			want: "mount an emptyDir",
		},
		{
			name: "two sources of one name",
			setup: func(t *testing.T) (string, []string) {
				a := secretVolume(t, map[string]string{"tls.key": "a"})
				b := secretVolume(t, map[string]string{"tls.key": "b"})
				return filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(a, "tls.key"), filepath.Join(b, "tls.key")}
			},
			usage: true,
			want:  "twice",
		},
		{
			name: "too many sources",
			setup: func(t *testing.T) (string, []string) {
				files := map[string]string{}
				var srcs []string
				for i := range maxSecretFiles + 1 {
					files[string(rune('a'+i))] = "x"
				}
				vol := secretVolume(t, files)
				for name := range files {
					srcs = append(srcs, filepath.Join(vol, name))
				}
				return filepath.Join(t.TempDir(), "secrets"), srcs
			},
			usage: true,
			want:  "at most",
		},
		{
			name: "a source that names the volume's own entries",
			setup: func(t *testing.T) (string, []string) {
				vol := secretVolume(t, map[string]string{"tls.key": "k"})
				return filepath.Join(t.TempDir(), "secrets"), []string{filepath.Join(vol, "..data")}
			},
			usage: true,
			want:  "..",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			to, srcs := tt.setup(t)
			assertRefused(t, to, srcs, tt.usage, tt.want)
		})
	}
}

// assertRefused runs a copy of srcs into to and fails the test unless it
// is refused, as a usage error if usage, saying want, with a fix if it
// is not a usage error, printing nothing and writing nothing into to.
func assertRefused(t *testing.T, to string, srcs []string, usage bool, want string) {
	t.Helper()
	out, errOut, err := runSecrets(append([]string{"copy", "--to", to}, srcs...)...)
	if err == nil {
		t.Fatalf("copy succeeded; want a refusal naming %q", want)
	}
	if _, isUsage := errors.AsType[usageError](err); isUsage != usage {
		t.Errorf("usage error %v, want %v: %v", isUsage, usage, err)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("refusal %q does not say %q", err, want)
	}
	if !usage && !strings.Contains(err.Error(), "fix:") {
		t.Errorf("refusal %q has no fix", err)
	}
	if out != "" || errOut != "" {
		t.Errorf("a refusal printed %q %q", out, errOut)
	}
	// Nothing is written on a refusal, so a refused run leaves no copy
	// for ariesd to start on.
	if entries, err := os.ReadDir(to); err == nil {
		for _, e := range entries {
			t.Errorf("a refusal left %s in %s", e.Name(), to)
		}
	}
}

func TestSecretsUsage(t *testing.T) {
	t.Parallel()
	to := t.TempDir()
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no subcommand", nil, "needs copy"},
		{"another subcommand", []string{"paste"}, "needs copy"},
		{"no --to", []string{"copy", "/etc/aries/tls/tls.key"}, "needs --to"},
		{"no source", []string{"copy", "--to", to}, "needs a file"},
		{"a relative --to", []string{"copy", "--to", "relative", "/x/tls.key"}, "absolute"},
		{"a relative source", []string{"copy", "--to", to, "relative/tls.key"}, "absolute"},
		{"a source that is a directory's path", []string{"copy", "--to", to, "/etc/aries/tls/"}, "not a directory"},
		{"an unknown flag", []string{"copy", "--from", "/x", "--to", to, "/x/tls.key"}, "-from"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, _, err := runSecrets(tt.args...)
			if _, ok := errors.AsType[usageError](err); !ok {
				t.Fatalf("secrets %q: %v, want a usage error", tt.args, err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("secrets %q: %q does not say %q", tt.args, err, tt.want)
			}
		})
	}
}
