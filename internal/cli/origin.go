package cli

import (
	"errors"

	"github.com/ariesworx/aries/internal/dispatch"
	"github.com/ariesworx/aries/internal/gitx"
	"github.com/ariesworx/aries/internal/proto"
)

// pinAt names a pin as BRANCH@SHORT, the commit origin's server named
// for its default branch, as a refusal or a note says where a file was
// read.
func pinAt(p dispatch.Pin) string {
	c := p.Commit
	if len(c) > 12 {
		c = c[:12]
	}
	return p.Branch + "@" + c
}

// originRefusal is the refusal of what, which reads its inputs from
// origin's server (dispatch.ExecGit.Pin) and never from a local ref, when
// that read failed with err. An origin that cannot be reached, or that
// was too slow, is unavailable: try again. A configuration that broke
// the read, or that the guard does not trust, and an answer that cannot
// be used, are a person's to repair. alt, when not "", is another way
// on, offered after the fix.
func originRefusal(what, alt string, err error) error {
	or := func(fix string) string {
		if alt != "" {
			return fix + ", or " + alt
		}
		return fix
	}
	var oe *dispatch.OriginError
	if !errors.As(err, &oe) {
		return proto.Errf(proto.CodeInvalid, or("run it again"), what+": "+err.Error())
	}
	switch oe.Failure {
	case gitx.Unreached, gitx.Slow:
		return proto.Errf(proto.CodeUnavailable, or("try again once origin answers `git ls-remote origin HEAD`"),
			what+": the default branch is read from origin's server, never a local ref: "+err.Error())
	case gitx.Unusable:
		return proto.Errf(proto.CodeInvalid, or("check that origin names a default branch (`git ls-remote --symref origin HEAD`)"),
			what+": "+err.Error())
	}
	return proto.Errf(proto.CodeInvalid, or("repair the checkout's git configuration for origin, as the message says"), what+": "+err.Error())
}
