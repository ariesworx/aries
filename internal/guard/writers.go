package guard

import (
	"path"
	"path/filepath"
	"strings"
)

// The files rsync, sort, curl, wget, perl -i, patch, split, tar -x and
// unzip write, read as cp's are so that the path rules (~/.ssh, popt's
// alias files, git's files, the policy's) apply to them
// (docs/design/guard.md §14, As built for file arguments; ar-nt5m5f2e).
// None of them is allowed outright by the guard's own rules; a policy or
// a user's setting that allows one (`Bash(rsync *)`) must still not let
// it write a protected path.
//
// A word not known before it runs is read as a target only where it is
// one: `-o "$F"` and rsync's destination ./"$D" are unreadable, while an
// unknown URL, source or archive leaves the targets read. An option
// whose name is not known (-"$X", --"$O"=x) may name a target, and is
// unreadable.

// writerSpec is how a program's options are read: the short options
// that take a value, written apart or attached (-o FILE, -oFILE, -so
// FILE), and the long ones that take one, after = or apart (--output
// FILE). With abbrev, a long option may be abbreviated as getopt_long
// takes it: to a prefix that names one option alone, among long and
// flags, its long options that take no value. rsync's popt and curl
// take none, so --partial is never --partial-dir.
type writerSpec struct {
	short  string
	long   []string
	abbrev bool
	flags  []string
}

// means reports whether a long option as written, name, is opt: the same,
// or, with abbrev, a prefix of opt and of no other option.
func (s writerSpec) means(name, opt string) bool {
	if name == opt {
		return true
	}
	if !s.abbrev || !abbreviates(name, opt) {
		return false
	}
	for _, list := range [][]string{s.long, s.flags} {
		for _, o := range list {
			if o != opt && abbreviates(name, o) {
				return false // another option, a flag among them
			}
		}
	}
	return true
}

// The programs' options that take a value. A short option missing here
// only has its value read as an operand.
var (
	rsyncSpec = writerSpec{short: "BfMTe@", long: []string{
		"--rsh", "--rsync-path", "--filter", "--exclude", "--include",
		"--exclude-from", "--include-from", "--files-from", "--backup-dir",
		"--suffix", "--temp-dir", "--partial-dir", "--compare-dest",
		"--copy-dest", "--link-dest", "--log-file", "--log-file-format",
		"--out-format", "--write-batch", "--only-write-batch", "--read-batch",
		"--password-file", "--chmod", "--chown", "--usermap", "--groupmap",
		"--block-size", "--max-size", "--min-size", "--max-delete",
		"--max-alloc", "--timeout", "--contimeout", "--modify-window",
		"--bwlimit", "--port", "--sockopts", "--address", "--iconv",
		"--checksum-choice", "--cc", "--compress-choice", "--zc",
		"--compress-level", "--zl", "--skip-compress", "--info", "--debug",
		"--stop-after", "--stop-at", "--outbuf", "--protocol",
		"--checksum-seed", "--remote-option", "--copy-as", "--early-input",
		"--stderr",
	}}
	sortSpec = writerSpec{short: "kotST", long: []string{
		"--key", "--output", "--field-separator", "--buffer-size",
		"--temporary-directory", "--batch-size", "--compress-program",
		"--files0-from", "--parallel", "--random-source", "--sort",
	}, abbrev: true, flags: []string{
		"--ignore-leading-blanks", "--dictionary-order", "--ignore-case",
		"--general-numeric-sort", "--ignore-nonprinting", "--month-sort",
		"--human-numeric-sort", "--numeric-sort", "--random-sort",
		"--reverse", "--version-sort", "--check", "--debug", "--merge",
		"--stable", "--unique", "--zero-terminated", "--help", "--version",
	}}
	curlSpec = writerSpec{short: "AbcCdDeEFHKmoPQrtTuUwxXyYz", long: []string{
		"--output", "--output-dir", "--dump-header", "--cookie-jar",
		"--trace", "--trace-ascii", "--stderr", "--libcurl", "--etag-save",
		"--etag-compare", "--hsts", "--alt-svc", "--header", "--data",
		"--data-raw", "--data-binary", "--data-urlencode", "--data-ascii",
		"--form", "--form-string", "--user", "--user-agent", "--referer",
		"--request", "--proxy", "--proxy-user", "--proxy-header", "--cookie",
		"--config", "--max-time", "--connect-timeout", "--retry",
		"--retry-delay", "--retry-max-time", "--cacert", "--capath",
		"--cert", "--cert-type", "--key", "--key-type", "--url",
		"--write-out", "--range", "--upload-file", "--continue-at",
		"--resolve", "--connect-to", "--limit-rate", "--max-filesize",
		"--interface", "--json", "--oauth2-bearer", "--unix-socket",
		"--abstract-unix-socket", "--speed-limit", "--speed-time", "--quote",
		"--ciphers", "--dns-servers", "--expect100-timeout",
		"--keepalive-time", "--local-port", "--max-redirs", "--netrc-file",
		"--noproxy", "--pass", "--proto", "--proto-redir", "--pubkey",
		"--tls-max", "--variable", "--crlfile", "--engine", "--preproxy",
		"--socks4", "--socks4a", "--socks5", "--socks5-hostname",
		"--telnet-option", "--time-cond", "--aws-sigv4", "--login-options",
		"--mail-from", "--mail-rcpt", "--mail-auth", "--create-file-mode",
		"--url-query", "--rate", "--ftp-port", "--krb", "--service-name",
		"--doh-url", "--happy-eyeballs-timeout-ms", "--parallel-max",
	}}
	wgetSpec = writerSpec{short: "eoaiBtOTwQPUlARDXIn", long: []string{
		"--output-document", "--directory-prefix", "--output-file",
		"--append-output", "--execute", "--input-file", "--base", "--tries",
		"--timeout", "--wait", "--waitretry", "--quota", "--user-agent",
		"--level", "--accept", "--reject", "--accept-regex", "--reject-regex",
		"--regex-type", "--domains", "--exclude-domains",
		"--exclude-directories", "--include-directories", "--header",
		"--post-data", "--post-file", "--body-data", "--body-file",
		"--method", "--user", "--password", "--http-user", "--http-password",
		"--ftp-user", "--ftp-password", "--proxy-user", "--proxy-password",
		"--load-cookies", "--save-cookies", "--referer", "--bind-address",
		"--limit-rate", "--cut-dirs", "--default-page", "--ca-certificate",
		"--ca-directory", "--certificate", "--certificate-type",
		"--private-key", "--private-key-type", "--config",
		"--restrict-file-names", "--rejected-log", "--hsts-file",
		"--warc-file", "--dns-timeout", "--connect-timeout", "--read-timeout",
		"--local-encoding", "--remote-encoding", "--progress",
		"--secure-protocol", "--backups", "--report-speed", "--use-askpass",
		"--retry-on-http-error", "--crl-file", "--pinnedpubkey",
		"--random-file", "--egd-file", "--ciphers", "--compression",
		"--start-pos", "--prefer-family", "--max-redirect",
	}, abbrev: true, flags: []string{
		"--version", "--help", "--background", "--quiet", "--verbose",
		"--no-verbose", "--debug", "--force-html", "--continue",
		"--timestamping", "--server-response", "--spider", "--no-clobber",
		"--no-directories", "--force-directories", "--no-host-directories",
		"--protocol-directories", "--recursive", "--mirror",
		"--page-requisites", "--convert-links", "--convert-file-only",
		"--backup-converted", "--adjust-extension", "--no-parent",
		"--span-hosts", "--relative", "--follow-ftp",
		"--no-check-certificate", "--content-disposition",
		"--trust-server-names", "--no-cookies", "--keep-session-cookies",
		"--ignore-length", "--no-cache", "--inet4-only", "--inet6-only",
		"--retry-connrefused", "--ask-password", "--no-proxy",
		"--delete-after", "--no-dns-cache", "--ignore-case", "--random-wait",
		"--no-http-keep-alive", "--auth-no-challenge", "--save-headers",
		"--content-on-error", "--no-glob", "--passive-ftp", "--no-passive-ftp",
		"--preserve-permissions", "--retr-symlinks", "--strict-comments",
		"--no-remove-listing", "--https-only", "--show-progress", "--unlink",
		"--xattr", "--no-config", "--no-netrc", "--iri", "--no-iri",
		"--no-hsts", "--no-use-server-timestamps", "--no-if-modified-since",
	}}
	patchSpec = writerSpec{short: "BDdFgioprVYz", long: []string{
		"--prefix", "--ifdef", "--directory", "--fuzz", "--get", "--input",
		"--output", "--strip", "--reject-file", "--version-control",
		"--basename-prefix", "--suffix", "--quoting-style", "--reject-format",
		"--read-only",
	}, abbrev: true, flags: []string{
		"--backup", "--batch", "--binary", "--dry-run", "--forward",
		"--force", "--ignore-whitespace", "--merge", "--normal", "--context",
		"--ed", "--unified", "--remove-empty-files", "--reverse", "--silent",
		"--quiet", "--set-time", "--set-utc", "--verbose", "--posix",
		"--follow-symlinks", "--backup-if-mismatch",
		"--no-backup-if-mismatch", "--help", "--version",
	}}
	splitSpec = writerSpec{short: "abClnt", long: []string{
		"--suffix-length", "--bytes", "--line-bytes", "--lines", "--number",
		"--separator", "--additional-suffix", "--filter",
	}, abbrev: true, flags: []string{
		"--elide-empty-files", "--unbuffered", "--verbose", "--help",
		"--version", "--numeric-suffixes", "--hex-suffixes",
	}}
	tarSpec = writerSpec{short: "bCfFgHIKLNTVX", long: []string{
		"--directory", "--file", "--blocking-factor", "--info-script",
		"--new-volume-script", "--listed-incremental", "--format",
		"--use-compress-program", "--starting-file", "--tape-length",
		"--newer", "--after-date", "--newer-mtime", "--files-from", "--label",
		"--exclude-from", "--exclude", "--exclude-tag", "--exclude-tag-under",
		"--exclude-tag-all", "--owner", "--group", "--mode", "--mtime",
		"--transform", "--xform", "--strip-components", "--suffix",
		"--to-command", "--rsh-command", "--record-size", "--volno-file",
		"--index-file", "--level", "--owner-map", "--group-map",
	}, abbrev: true, flags: []string{
		"--extract", "--get", "--create", "--list", "--append", "--update",
		"--concatenate", "--catenate", "--delete", "--diff", "--compare",
		"--test-label", "--gzip", "--gunzip", "--ungzip", "--bzip2", "--xz",
		"--zstd", "--lzip", "--lzma", "--lzop", "--compress", "--uncompress",
		"--auto-compress", "--no-auto-compress", "--verbose", "--verify",
		"--keep-old-files", "--keep-newer-files", "--keep-directory-symlink",
		"--skip-old-files", "--overwrite", "--overwrite-dir",
		"--no-overwrite-dir", "--unlink-first", "--recursive-unlink",
		"--remove-files", "--preserve-permissions", "--same-permissions",
		"--no-same-permissions", "--preserve-order", "--same-order",
		"--same-owner", "--no-same-owner", "--numeric-owner",
		"--absolute-names", "--dereference", "--hard-dereference",
		"--one-file-system", "--sparse", "--ignore-zeros",
		"--ignore-failed-read", "--to-stdout", "--totals", "--wildcards",
		"--no-wildcards", "--wildcards-match-slash",
		"--no-wildcards-match-slash", "--anchored", "--no-anchored",
		"--ignore-case", "--no-ignore-case", "--recursion", "--no-recursion",
		"--null", "--no-null", "--verbatim-files-from",
		"--no-verbatim-files-from", "--unquote", "--no-unquote",
		"--interactive", "--confirmation", "--block-number", "--check-links",
		"--multi-volume", "--show-defaults", "--show-omitted-dirs",
		"--show-transformed-names", "--show-stored-names", "--exclude-vcs",
		"--exclude-vcs-ignores", "--exclude-backups", "--exclude-caches",
		"--exclude-caches-under", "--exclude-caches-all", "--touch",
		"--delay-directory-restore", "--no-delay-directory-restore",
		"--seek", "--no-seek", "--utc", "--full-time", "--acls", "--no-acls",
		"--xattrs", "--no-xattrs", "--selinux", "--no-selinux",
		"--check-device", "--no-check-device", "--incremental", "--posix",
		"--help", "--usage", "--version",
	}}
	unzipSpec = writerSpec{short: "dPIO"}
)

// writerArgs are a program's arguments as a writerSpec reads them.
type writerArgs struct {
	spec     writerSpec
	opts     []opt
	operands []Word
	// why says an option's name was not known before it runs: it may be
	// one that names a file the program writes.
	why string
}

// writerOptionWhy is why an option not known makes a command unreadable.
const writerOptionWhy = "an option it is given is not known before it runs, and may name a file it writes"

// read reads args by the spec. A word not known is an operand unless its
// known start is a dash: then its options are read up to the first
// expansion, and an expansion where an option's name would be leaves it
// unread.
func (s writerSpec) read(args []Word) writerArgs {
	a := writerArgs{spec: s}
	takes := func(name string) bool {
		for _, l := range s.long {
			if s.means(name, l) {
				return true
			}
		}
		return false
	}
	// rest is the value given in the same word after an option, t[i:].
	rest := func(w Word, t string, i int) Word {
		if w.Known {
			return Word{Text: t[i:], Known: true}
		}
		v := t[i:]
		if strings.IndexByte(v, expansion) < 0 {
			return Word{Text: v, Known: true}
		}
		return Word{Text: strings.ReplaceAll(v, "\x00", ""), pattern: v, Split: w.Split}
	}
	for i := 0; i < len(args); i++ {
		w := args[i]
		t := w.Text
		if !w.Known {
			t = w.pattern
			if t == "" {
				t = w.Text
			}
		}
		switch {
		case w.Known && t == "--":
			a.operands = append(a.operands, args[i+1:]...)
			return a
		case !strings.HasPrefix(t, "-") || t == "-":
			a.operands = append(a.operands, w)
		case strings.HasPrefix(t, "--"):
			name, _, eq := strings.Cut(t, "=")
			if strings.IndexByte(name, expansion) >= 0 {
				a.why = writerOptionWhy
				continue
			}
			o := opt{name: name}
			switch {
			case eq:
				o.value = rest(w, t, len(name)+1)
			case takes(name) && i+1 < len(args):
				i++
				o.value = args[i]
			}
			a.opts = append(a.opts, o)
		default:
			for j := 1; j < len(t); j++ {
				c := t[j]
				if c == expansion || !w.Known && strings.IndexByte("*?[{", c) >= 0 {
					a.why = writerOptionWhy
					break
				}
				if strings.IndexByte(s.short, c) < 0 {
					a.opts = append(a.opts, opt{name: "-" + string(c)})
					continue
				}
				o := opt{name: "-" + string(c)}
				switch {
				case j+1 < len(t):
					o.value = rest(w, t, j+1)
				case i+1 < len(args):
					i++
					o.value = args[i]
				}
				a.opts = append(a.opts, o)
				break
			}
		}
	}
	return a
}

// values are the values of every option given among names, in order: a
// short one by its letter (-o), a long one written out or abbreviated
// (means).
func (a writerArgs) values(names ...string) []Word {
	var ws []Word
	for _, o := range a.opts {
		for _, n := range names {
			if o.name == n || strings.HasPrefix(n, "--") && a.spec.means(o.name, n) {
				ws = append(ws, o.value)
				break
			}
		}
	}
	return ws
}

// has reports whether any of names was given.
func (a writerArgs) has(names ...string) bool {
	return len(a.values(names...)) > 0
}

// stdout reports whether a file's value is -, which these programs take
// for their standard output.
func stdout(w Word) bool {
	return w.Known && w.Text == "-"
}

// joinWord is base under dir; a dir not known stays not known.
func joinWord(dir Word, base string) Word {
	if dir.Known {
		return Word{Text: filepath.Join(dir.Text, base), Known: true}
	}
	return underWord(dir, base)
}

// relativeTo is w read from dir when it is a relative path known before
// the command runs, and w itself otherwise.
func relativeTo(dir, w Word) Word {
	if !w.Known || filepath.IsAbs(w.Text) {
		return w
	}
	return joinWord(dir, w.Text)
}

// suffixWord is w with suffix after its last element (rsync's
// --write-batch FILE writes FILE.sh too).
func suffixWord(w Word, suffix string) Word {
	if w.Known {
		return Word{Text: w.Text + suffix, Known: true}
	}
	v := w
	v.Text += suffix
	if v.pattern != "" {
		v.pattern += suffix
	}
	return v
}

// writerTargets are the files name's arguments say it writes, when name
// is one of the programs read here (ok). why is set when the files
// themselves come later (xargs) and are not known.
func writerTargets(name string, args []Word, tail bool) (ts []fileTarget, why string, ok bool) {
	file := func(w Word) {
		if !stdout(w) {
			ts = append(ts, fileTarget{w: w, verb: verbWrite})
		}
	}
	// holder is a directory that receives names not known before the
	// command runs (an archive's): denied where a path rule denies a name
	// in it, and a home or /etc (fileTarget.names).
	holder := func(w Word) {
		ts = append(ts, fileTarget{w: w, verb: verbWrite, names: true})
	}
	const later = "the files it writes are not known before it runs"
	var a writerArgs
	switch name {
	case "rsync":
		a = rsyncSpec.read(args)
		ts = rsyncTargets(a)
		if tail {
			why = later
		}
	case "sort":
		a = sortSpec.read(args)
		for _, w := range a.values("-o", "--output") {
			file(w)
		}
	case "curl":
		a = curlSpec.read(args)
		dirs := a.values("--output-dir")
		dir := Word{Text: ".", Known: true}
		if len(dirs) > 0 {
			dir = dirs[len(dirs)-1]
			file(dir)
		}
		for _, w := range a.values("-o", "--output") {
			if !stdout(w) {
				file(relativeTo(dir, w))
			}
		}
		if a.has("-O", "--remote-name", "--remote-name-all") {
			if tail {
				why = later
			}
			for _, u := range a.operands {
				for _, b := range urlBases(u, true) {
					file(joinWord(dir, b))
				}
			}
		}
		for _, w := range a.values("-D", "--dump-header", "-c", "--cookie-jar", "--trace", "--trace-ascii", "--stderr", "--libcurl", "--etag-save", "--hsts", "--alt-svc") {
			file(w)
		}
	case "wget":
		a = wgetSpec.read(args)
		dir := Word{Text: ".", Known: true}
		if ds := a.values("-P", "--directory-prefix"); len(ds) > 0 {
			dir = ds[len(ds)-1]
			file(dir)
		}
		if docs := a.values("-O", "--output-document"); len(docs) > 0 {
			for _, w := range docs {
				file(w)
			}
		} else {
			// Each URL's last element, under the prefix.
			if tail {
				why = later
			}
			for _, u := range a.operands {
				for _, b := range urlBases(u, false) {
					file(joinWord(dir, b))
				}
			}
		}
		for _, w := range a.values("-o", "--output-file", "-a", "--append-output", "--save-cookies", "--rejected-log", "--hsts-file") {
			file(w)
		}
	case "perl":
		files, inPlace, unknownOpt := perlFiles(args)
		if unknownOpt {
			a.why = writerOptionWhy
		}
		if inPlace {
			if tail {
				why = later
			}
			for _, w := range files {
				file(w)
			}
		}
	case "patch":
		a = patchSpec.read(args)
		dir := Word{Text: ".", Known: true}
		if ds := a.values("-d", "--directory"); len(ds) > 0 {
			dir = ds[len(ds)-1]
		}
		if len(a.operands) > 0 {
			file(relativeTo(dir, a.operands[0]))
		}
		for _, w := range a.values("-o", "--output", "-r", "--reject-file") {
			if !stdout(w) {
				file(relativeTo(dir, w))
			}
		}
		if tail {
			why = later
		}
	case "split":
		a = splitSpec.read(args)
		if len(a.operands) >= 2 {
			file(a.operands[1])
		} else if tail {
			why = later
		}
	case "tar":
		a = tarSpec.read(tarDashed(args))
		if a.has("-x", "--extract", "--get") {
			for _, w := range a.values("-C", "--directory") {
				holder(w)
			}
		}
	case "unzip":
		a = unzipSpec.read(args)
		if !a.has("-l", "-t", "-p", "-c", "-v", "-z", "-Z") {
			for _, w := range a.values("-d") {
				holder(w)
			}
		}
	default:
		return nil, "", false
	}
	if why == "" {
		why = a.why
	}
	return ts, why, true
}

// rsyncTargets are what rsync writes: its destination, the last operand
// when it is local, and each source's name under it, or, for a source
// whose contents it copies (src/, ., host:, -R's paths, a word not
// known), names not known in it; the directories --backup-dir,
// --partial-dir and --temp-dir name, read from the destination when
// relative; and --log-file and a batch's FILE and FILE.sh. A remote
// destination writes nothing here.
func rsyncTargets(a writerArgs) []fileTarget {
	var ts []fileTarget
	for _, w := range a.values("--log-file") {
		ts = append(ts, fileTarget{w: w, verb: verbWrite})
	}
	batch := a.values("--write-batch", "--only-write-batch")
	for _, w := range batch {
		ts = append(ts, fileTarget{w: w, verb: verbWrite}, fileTarget{w: suffixWord(w, ".sh"), verb: verbWrite})
	}
	ops := a.operands
	if len(ops) == 0 || a.has("--only-write-batch") || a.has("--list-only") {
		return ts
	}
	dest := ops[len(ops)-1]
	if rsyncRemote(dest) {
		return ts
	}
	if len(ops) == 1 {
		if a.has("--read-batch") {
			ts = append(ts, fileTarget{w: dest, verb: verbWrite, names: true})
		}
		return ts // rsync src: a listing
	}
	tree := a.has("-r", "-a", "--recursive", "--archive")
	relative := a.has("-R", "--relative")
	// The destination receives names not known when any source's
	// contents are copied; otherwise it is read as cp's is.
	contents := false
	var under []fileTarget
	for _, s := range ops[:len(ops)-1] {
		t := rsyncPath(s)
		base := path.Base(filepath.ToSlash(strings.TrimSuffix(t, "/")))
		if !s.Known || relative || strings.HasSuffix(t, "/") || t == "" || base == "." || base == ".." || base == "/" {
			contents = true
			continue
		}
		under = append(under, fileTarget{w: joinWord(dest, base), verb: verbWrite, holds: tree})
	}
	if contents {
		ts = append(ts, fileTarget{w: dest, verb: verbWrite, names: true})
	} else {
		ts = append(ts, fileTarget{w: dest, verb: verbWrite, holds: tree, intoDir: true})
	}
	ts = append(ts, under...)
	for _, w := range a.values("--backup-dir", "--partial-dir", "--temp-dir", "-T") {
		ts = append(ts, fileTarget{w: relativeTo(dest, w), verb: verbWrite})
	}
	return ts
}

// rsyncRemote reports whether an operand names a remote path: an rsync://
// URL, or a host before a colon that comes before any slash (host:path,
// host::module), as rsyncHostspec reads it; for a word not known, its
// pattern (~/.popt is local, "$H":x remote).
func rsyncRemote(w Word) bool {
	s := w.Text
	if !w.Known && w.pattern != "" {
		s = w.pattern
	}
	if len(s) >= len(rsyncURL) && strings.EqualFold(s[:len(rsyncURL)], rsyncURL) {
		return true
	}
	_, _, remote := rsyncHostspec(s, false)
	return remote
}

// rsyncPath is an operand's path without its host: what follows
// host: or host:: (a module's path), or an rsync:// URL's host.
func rsyncPath(w Word) string {
	s := w.Text
	if !w.Known {
		return s
	}
	url := len(s) >= len(rsyncURL) && strings.EqualFold(s[:len(rsyncURL)], rsyncURL)
	spec := s
	if url {
		spec = s[len(rsyncURL):]
	}
	_, end, remote := rsyncHostspec(spec, url)
	if !remote {
		return s
	}
	return strings.TrimLeft(spec[end:], ":")
}

// urlBases are the names curl -O or wget gives what a URL fetches: its
// path's last element, without a query or a fragment, for each URL curl
// expands from a brace list (glob: {a,b}). A URL with no last element
// gives none: curl refuses it, and wget names it index.html.
func urlBases(u Word, glob bool) []string {
	if !u.Known {
		return nil
	}
	s := u.Text
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	_, p, ok := strings.Cut(s, "/")
	if !ok || p == "" || strings.HasSuffix(p, "/") {
		return nil
	}
	base := path.Base(p)
	if !glob {
		return []string{base}
	}
	alts := braceAlts(base, 64)
	if alts == nil {
		return []string{base}
	}
	return alts
}

// perlFiles are the files perl -i edits in place: its operands after the
// script, which is -e's or -E's value or else the first operand. Each
// switch cluster is read as perl reads it: -e and -E take the rest of
// the word or the next; -i takes the rest as a backup's suffix; -I, -M,
// -m, -x, -d, -D, -C, -F and -V take the rest; -l and -0 take octal
// digits, and -0x hex ones.
// unknownOpt says a switch was not known before it runs.
func perlFiles(args []Word) (files []Word, inPlace, unknownOpt bool) {
	script := false
	i := 0
loop:
	for ; i < len(args); i++ {
		w := args[i]
		t := w.Text
		if !w.Known {
			p := w.pattern
			if p == "" {
				p = t
			}
			if strings.HasPrefix(p, "-") {
				unknownOpt = true
			}
			break
		}
		switch {
		case t == "--":
			i++
			break loop
		case t == "-" || !strings.HasPrefix(t, "-"):
			break loop
		}
		for j := 1; j < len(t); j++ {
			c := t[j]
			switch {
			case c == 'e' || c == 'E':
				script = true
				if j+1 == len(t) {
					i++ // the next word is the script
				}
				j = len(t)
			case c == 'i':
				inPlace = true
				j = len(t)
			case c == 'I' && j+1 == len(t):
				i++ // -I DIR
			case strings.IndexByte("IMmxdDCFV", c) >= 0:
				j = len(t)
			case c == 'l' || c == '0':
				// Octal digits; hex ones only after -0x (-0x1F).
				digits := "01234567"
				if c == '0' && j+1 < len(t) && (t[j+1] == 'x' || t[j+1] == 'X') {
					j++
					digits = "0123456789abcdefABCDEF"
				}
				for j+1 < len(t) && strings.IndexByte(digits, t[j+1]) >= 0 {
					j++
				}
			}
		}
	}
	if i > len(args) {
		return nil, inPlace, unknownOpt
	}
	files = args[i:]
	if !script && len(files) > 0 {
		files = files[1:]
	}
	return files, inPlace, unknownOpt
}

// tarDashed is tar's arguments with a first word in the old style (xf
// a.tar, xfC a.tar DIR) written as dashed options, each letter that
// takes a value given the next word, in order.
func tarDashed(args []Word) []Word {
	if len(args) == 0 || !args[0].Known {
		return args
	}
	t := args[0].Text
	if t == "" || strings.HasPrefix(t, "-") || strings.Trim(t, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
		return args
	}
	out := []Word{}
	next := 1
	for _, c := range t {
		out = append(out, Word{Text: "-" + string(c), Known: true})
		if strings.ContainsRune(tarSpec.short, c) && next < len(args) {
			out = append(out, args[next])
			next++
		}
	}
	return append(out, args[next:]...)
}
