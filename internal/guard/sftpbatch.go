package guard

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// sftpBatchRule is the built-in rule of sftp's batch commands that run
// a local command, which the guard never reads: sftp runs a line that
// begins with ! through the shell, and lls with the rest of its line
// too, so `sftp -b - h <<< '!gh pr merge 1'` would run anything through
// an allowed sftp (ar-jp3adv6x).
var sftpBatchRule = Rule{Fix: "sftp runs a batch line that begins with ! (or lls) through the shell, and the guard does not read it: give -b a file that holds no such line, written in a command of its own before this one, never -b - or commands through a pipe or a redirection; run the local command as one of its own"}

// sftpBatchSubject is what each denial of the rule names.
const sftpBatchSubject = "sftp's batch commands, which may run a local command"

// sftpBatchMax is the largest batch file the guard reads, and
// sftpLineMax the longest line: sftp reads a line with fgets into 2,048
// bytes, so the tail of a longer one is read as a line of its own.
const (
	sftpBatchMax = 64 << 10
	sftpLineMax  = 1000
)

// sftpBlank is sftp's whitespace in a batch line (WHITESPACE, sftp.c).
const sftpBlank = " \t\r\n"

// sftpBatch denies sftp's batch commands that may run a local command.
// Each -b's file is read, and denied unless it is a regular file, known
// before the command runs, outside /proc, /dev and /sys, given to an
// sftp that is the line's only command (with its wrappers) in the
// foreground and with no cd before it, that the guard reads in full
// with no line that runs one (sftpRunsLocal). -b - reads them from standard input, and so does
// sftp with no -b: either is denied where the line feeds it (a pipe or
// a redirection that reads, Script.Stdin), and -b - wherever it is.
// The file is read when the guard decides: a process already running,
// such as one an earlier call left in the background, that rewrites it
// afterwards is beyond the guard, as any file a command reads is.
func (ch *checker) sftpBatch(args []Word) {
	opts, _, _ := sshOpts("sftp", args, false)
	batch := false
	for _, o := range opts {
		if o.flag != 'b' {
			continue
		}
		batch = true
		v := o.val
		switch {
		case !v.Known:
			ch.deny(denial(ch.p, sftpBatchRule, sftpBatchSubject+" (`-b` with a file not known)", true))
			return
		case v.Text == "-":
			ch.deny(denial(ch.p, sftpBatchRule, sftpBatchSubject+" (`-b -`, read from standard input)", false))
			return
		}
		path := v.Text
		if !filepath.IsAbs(path) {
			if ch.dirChanged {
				ch.deny(denial(ch.p, sftpBatchRule, sftpBatchSubject+" (`-b` with a relative file after a cd)", true))
				return
			}
			path = filepath.Join(ch.c.Cwd, path)
		}
		if !ch.alone {
			// sftp opens the file at its start and reads its lines once
			// connected: a command before it, beside it or after it in
			// the line may write the file between the guard's read and
			// sftp's.
			ch.deny(denial(ch.p, sftpBatchRule, sftpBatchSubject+" (`-b` in a line with another command, or in the background, which may write the file)", false))
			return
		}
		if why := sftpBatchFile(path); why != "" {
			ch.deny(denial(ch.p, sftpBatchRule, sftpBatchSubject+" (`-b` with a file that "+why+")", false))
			return
		}
	}
	if !batch && ch.stdin {
		ch.deny(denial(ch.p, sftpBatchRule, sftpBatchSubject+" (read from standard input, in a line with a pipe or a redirection that reads)", false))
	}
}

// sftpPseudo are the trees whose files name the reading process or a
// device: /proc/self/cmdline is the guard's own argv when the guard
// reads it and sftp's when sftp does, and /dev/fd and /dev/stdin are
// the reader's descriptors.
var sftpPseudo = []string{"/proc", "/dev", "/sys"}

// sftpBatchFile reads a batch file and says why it is denied, or "".
// The path is followed through its links first, and one under /proc,
// /dev or /sys is denied, by its name and where it leads. It opens no
// FIFO or device: the file must be regular before and once opened
// (without blocking), the same file, and hold the bytes its size says
// (procfs gives a size of 0).
func sftpBatchFile(path string) string {
	if sftpPseudoPath(path) {
		return "is under /proc, /dev or /sys, which name the reading process or a device"
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "cannot be read"
	}
	if sftpPseudoPath(resolved) {
		return "is under /proc, /dev or /sys, which name the reading process or a device"
	}
	path = resolved
	fi, err := os.Stat(path)
	switch {
	case err != nil:
		return "cannot be read"
	case !fi.Mode().IsRegular():
		return "is not a regular file"
	case fi.Size() > sftpBatchMax:
		return "is larger than 64 KiB"
	}
	f, err := os.OpenFile(path, os.O_RDONLY|openNonblock, 0) //nolint:gosec // a batch file the command names, read, never run
	if err != nil {
		return "cannot be read"
	}
	defer func() { _ = f.Close() }()
	if got, err := f.Stat(); err != nil || !got.Mode().IsRegular() || !os.SameFile(fi, got) {
		return "changed while it was read"
	}
	b, err := io.ReadAll(io.LimitReader(f, sftpBatchMax+1))
	switch {
	case err != nil:
		return "cannot be read"
	case len(b) > sftpBatchMax:
		return "is larger than 64 KiB"
	case int64(len(b)) != fi.Size():
		return "changed while it was read, or is not the size it says"
	}
	for line := range bytes.SplitSeq(b, []byte("\n")) {
		if len(line) > sftpLineMax {
			return "has a line longer than 1,000 bytes, which sftp may read as two"
		}
		if sftpRunsLocal(string(line)) {
			return "holds a line that runs a local command (! or lls)"
		}
	}
	return ""
}

// sftpPseudoPath reports whether a path, cleaned, is one of sftpPseudo
// or under one.
func sftpPseudoPath(p string) bool {
	p = filepath.ToSlash(filepath.Clean(p))
	for _, root := range sftpPseudo {
		if p == root || strings.HasPrefix(p, root+"/") {
			return true
		}
	}
	return false
}

// sftpRunsLocal reports whether sftp runs a batch line through the
// local shell: after blanks and the prefixes - (ignore errors) and @
// (no echo), in any order, a line whose command begins with !, or whose
// first word is lls, without case, with anything after it (lls alone
// runs ls with no arguments). Quotes and backslashes are dropped first,
// so a quoted "!" or 'lls' is denied too.
func sftpRunsLocal(line string) bool {
	s := strings.TrimLeft(line, sftpBlank+"-@")
	s = strings.NewReplacer(`"`, "", "'", "", `\`, "").Replace(s)
	if strings.HasPrefix(s, "!") {
		return true
	}
	f := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune(sftpBlank, r) })
	return len(f) > 1 && strings.EqualFold(f[0], "lls")
}
