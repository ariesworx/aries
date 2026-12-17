package guard

import "strings"

// sshProgramRule is the built-in rule of the program scp or sftp runs
// in place of ssh, which the guard never reads: `scp -S /tmp/evil a
// b:c` would run a program the agent wrote through an allowed scp
// (ar-7uih6vrf).
var sshProgramRule = Rule{Fix: "scp and sftp run that program in place of ssh, and the guard does not read it: give no -S or -D, since scp and sftp run ssh without one, and use -o or -J for what the connection needs"}

// sshProgramFlags are, for scp and sftp, the options whose value names a
// program they run: -S, the program for the connection, and -D, a
// server run in place of one (sftp's, and scp's undocumented).
var sshProgramFlags = map[string]string{"scp": "SD", "sftp": "SD"}

// sshProgPrograms denies scp's and sftp's -S and -D, whatever the value:
// ssh, the program they run without one, included. A value not known
// before it runs is denied as one that cannot be ruled out.
func (ch *checker) sshProgPrograms(prog string, args []Word) {
	flags := sshProgramFlags[prog]
	if flags == "" {
		return
	}
	opts, _, _ := sshOpts(prog, args)
	for _, o := range opts {
		if strings.IndexByte(flags, o.flag) >= 0 {
			ch.deny(denial(ch.p, sshProgramRule, "`"+prog+" -"+string(o.flag)+"`, a program it runs in place of ssh,", !o.val.Known))
			return
		}
	}
}
