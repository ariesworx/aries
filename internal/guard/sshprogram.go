package guard

// sshProgramRule is the built-in rule of the program scp or sftp runs
// in place of ssh, which the guard never reads: `scp -S /tmp/evil a
// b:c` would run a program the agent wrote through an allowed scp
// (ar-7uih6vrf).
var sshProgramRule = Rule{Fix: "scp and sftp run that program in place of ssh, and the guard does not read it: give no -S or -D, since scp and sftp run ssh without one, and use -o or -J for what the connection needs"}

// sshProgPrograms denies scp's and sftp's -S, the program for the
// connection, and -D, a server run in place of one (sftp's, and scp's
// undocumented), whatever the value: ssh, the program they run without
// one, included. A value not known before it runs is denied as one that
// cannot be ruled out. A word that may be an option, the words xargs
// appends among them, is sshProgCommands's denial, which comes first.
func (ch *checker) sshProgPrograms(prog string, args []Word) {
	if prog == "ssh" {
		return // ssh's -S is its control socket, -D a dynamic forward
	}
	opts, _, _ := sshOpts(prog, args, false)
	for _, o := range opts {
		if o.flag == 'S' || o.flag == 'D' {
			ch.deny(denial(ch.p, sshProgramRule, "`"+prog+" -"+string(o.flag)+"`, a program it runs in place of ssh,", !o.val.Known))
			return
		}
	}
}
