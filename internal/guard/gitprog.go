package guard

import (
	"slices"
	"strings"
)

// Programs git runs (docs/design/guard.md, As built: push to the
// origin). git runs a program a configuration key, a variable or an
// option names (core.fsmonitor, core.pager, GIT_EDITOR, rebase --exec),
// and the guard does not read that program: `git -c core.fsmonitor="git
// push URL HEAD" status` would push anywhere through an allowed git
// status. So, whatever the policy says, the guard denies setting such a
// key with git -c, --config-env or git config, setting such a variable
// in front of a command or exporting it, and the subcommands and
// options that run a command they are given. What git runs from a
// configuration already in place before the session is the person's,
// as ~/.gitconfig is.

// gitProgramRule is the built-in rule of a key or variable that names a
// program git runs.
var gitProgramRule = Rule{Fix: "set no git configuration or variable that names a program git runs (an editor, a pager, hooks, fsmonitor, ssh, a diff, merge or filter driver, a credential helper): run the program as a command of its own"}

// gitRunsFix is the fix of the subcommands and options that run a
// command they are given.
const gitRunsFix = "git would run a command the guard does not read: run that command as one of its own"

// builtinRuns are the built-in rules of git subcommands and options that
// run a command they are given, or run programs from a template or a
// configuration they set. They are not copied into Claude Code's rules
// (Coarse): the guard reads each, and the copy is the coarse one.
var builtinRuns = []Rule{
	{Words: []string{"git", "rebase"}, Flags: []string{"-x", "--exec"}, Fix: gitRunsFix},
	{Words: []string{"git", "submodule", "foreach"}, Fix: gitRunsFix},
	{Words: []string{"git", "bisect", "run"}, Fix: gitRunsFix},
	{Words: []string{"git", "difftool"}, Flags: []string{"-x", "--extcmd"}, Fix: gitRunsFix},
	{Words: []string{"git", "filter-branch"}, Fix: gitRunsFix},
	{Words: []string{"git", "grep"}, Flags: []string{"-O", "--open-files-in-pager"}, Fix: gitRunsFix},
	{Words: []string{"git", "fetch"}, Flags: []string{"--upload-pack"}, Fix: gitRunsFix},
	{Words: []string{"git", "pull"}, Flags: []string{"--upload-pack"}, Fix: gitRunsFix},
	{Words: []string{"git", "ls-remote"}, Flags: []string{"--upload-pack", "--exec"}, Fix: gitRunsFix},
	{Words: []string{"git", "archive"}, Flags: []string{"--exec", "--remote"}, Fix: gitRunsFix},
	{Words: []string{"git", "clone"}, Flags: []string{"-u", "--upload-pack", "-c", "--config", "--template"}, Fix: gitRunsFix},
	{Words: []string{"git", "init"}, Flags: []string{"--template"}, Fix: gitRunsFix},
	{Words: []string{"git", "send-email"}, Fix: gitRunsFix},
	{Words: []string{"git", "instaweb"}, Fix: gitRunsFix},
}

// gitProgramKey reports whether a git config key, in any case, names a
// program git runs, or a template, hooks or a protocol that runs one.
func gitProgramKey(k string) bool {
	k = strings.ToLower(k)
	switch k {
	case "core.fsmonitor", "core.pager", "core.editor", "sequence.editor", "core.hookspath", "core.sshcommand",
		"core.gitproxy", "core.askpass", "core.alternaterefscommand", "diff.external", "credential.helper",
		"interactive.difffilter", "uploadpack.packobjectshook", "init.templatedir", "gpg.program", "ssh.variant":
		return true
	}
	for _, p := range [...]string{"pager.", "filter.", "difftool.", "mergetool.", "protocol.", "sendemail.", "browser.", "man.", "gpg."} {
		if strings.HasPrefix(k, p) {
			return true
		}
	}
	section, rest, ok := strings.Cut(k, ".")
	if !ok {
		return false
	}
	i := strings.LastIndexByte(rest, '.')
	if i < 0 {
		return false
	}
	switch name := rest[i+1:]; section {
	case "diff":
		return name == "command" || name == "textconv"
	case "merge":
		return name == "driver"
	case "credential":
		return name == "helper"
	case "remote":
		return name == "uploadpack" || name == "receivepack" || name == "vcs"
	}
	return false
}

// gitProgramSection reports whether a section's name, renamed to or
// from, could hold a key gitProgramKey names.
func gitProgramSection(s string) bool {
	s, _, _ = strings.Cut(strings.ToLower(s), ".")
	return slices.Contains([]string{"core", "sequence", "diff", "credential", "interactive", "uploadpack", "init", "gpg", "ssh",
		"pager", "filter", "difftool", "mergetool", "protocol", "sendemail", "browser", "man", "merge", "remote"}, s)
}

// gitProgramVars are the variables that name a program git, or the
// programs it starts, run.
var gitProgramVars = []string{"GIT_EDITOR", "GIT_SEQUENCE_EDITOR", "GIT_PAGER", "GIT_SSH", "GIT_SSH_COMMAND",
	"GIT_PROXY_COMMAND", "GIT_EXTERNAL_DIFF", "GIT_ASKPASS", "SSH_ASKPASS", "GIT_EXEC_PATH", "GIT_TEMPLATE_DIR",
	"EDITOR", "VISUAL", "PAGER"}

// gitProgram denies setting a variable gitProgramVars names, and
// reports whether it did.
func (ch *checker) gitProgram(name string) bool {
	name = strings.TrimSuffix(name, "+")
	if !slices.Contains(gitProgramVars, name) {
		return false
	}
	ch.deny(denial(ch.p, gitProgramRule, "setting `"+name+"`", false))
	return true
}

// gitPrograms checks a git command's -c and --config-env before its
// subcommand, and git config's writes, for a key that names a program.
func (ch *checker) gitPrograms(args []Word, tail bool) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.Known || !strings.HasPrefix(a.Text, "-") {
			break
		}
		name, value, eq := strings.Cut(a.Text, "=")
		v := Word{Text: value, Known: true}
		switch {
		case !eq && slices.Contains(gitGlobalValue, a.Text):
			if i+1 >= len(args) {
				return
			}
			i++
			v = args[i]
		case !eq:
			continue
		}
		if name != "-c" && name != "--config-env" {
			continue
		}
		k, _, _ := strings.Cut(v.Text, "=")
		if !v.Known || gitProgramKey(k) {
			ch.deny(denial(ch.p, gitProgramRule, "git -c or --config-env of a key that names a program", !v.Known))
			return
		}
	}
	m, rest := ch.matchWords("git", []string{"config"}, args, tail)
	if m == matched {
		m = configWriteFunc(gitProgramKey, gitProgramSection, rest, tail)
	}
	if m != noMatch {
		ch.deny(denial(ch.p, gitProgramRule, "git config of a key that names a program", m == unsure))
	}
}
