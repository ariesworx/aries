package mcpserver

import (
	"errors"
	"strings"

	"github.com/ariesworx/aries/internal/client"
	"github.com/ariesworx/aries/internal/offline"
	"github.com/ariesworx/aries/internal/outbox"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/safetext"
)

// explain rephrases an error for an agent (design §12 item 5). The server's
// code and message are kept; its fix, written for a person at a shell
// (`aries show …`), becomes the agent's next step in terms of tools.
// Fixes only a person can carry out (keys, config, upgrades) are handed to
// the user, quoted: the server chose that text, so it is relayed as data
// for the user, never as the agent's instruction (C-4). The message is
// the server's too, escaped onto one line so it cannot add a fix line.
// Only the server's own refusals (client.FromServer) are relayed
// unquoted as a whole: every message and fix aries builds itself quotes,
// by construction, whatever text from outside aries it carries
// (safetext.Outside; docs/design/setup.md §3.1), which relayFix then
// labels as aries's.
func explain(err error) toolErr {
	var lost *lostError
	var dial *dialError
	var unq *unqueuedError
	var maybe *maybeAppliedError
	var pe *proto.Error
	errors.As(err, &pe)
	e := toolErr{Code: string(proto.CodeUnavailable), Message: err.Error()}
	if pe != nil {
		e.Code, e.Message = string(pe.Code), pe.Message
	}
	e.Message = safetext.Line(e.Message)
	var off *offlineRead
	switch {
	case errors.As(err, &maybe):
		e.Fix = sendLostStep
	case errors.As(err, &off):
		// What everyone is doing now, from a copy, is wrong in the way
		// that has two sessions take the same work (design §18.6).
		e.Message += "; " + off.tool + " is not answered from this machine's copy, since it says what others are doing now (" + offline.LastReachedLine(off.last) + ")"
		e.Fix = "carry on with the work you hold (prime and show answer from this machine's copy) and call " + off.tool +
			" again later; if it still fails, tell the user"
	case client.ClosedBeforeHandshake(err):
		// sshd turns an address away for a while after failed or
		// dropped connections, and every attempt meanwhile can lengthen
		// that: the person must know, and the agent must not loop.
		e.Fix = hangUpFix()
		if errors.As(err, &unq) {
			e.Fix = "this was not queued (" + unq.why + "); " + e.Fix
		}
		e.Fix += relayFix(err, pe)
	case errors.As(err, &unq):
		// No claim is taken, and nothing undone, without the server
		// (design §14, decision 39): the agent goes on with what it holds.
		e.Fix = "aries cannot reach its server, and this was not queued (" + unq.why +
			"): carry on with the work you hold and call it again later; if it still fails, tell the user"
	case errors.Is(err, offline.ErrNotQueued) && errors.Is(err, outbox.ErrSecret):
		e.Fix = nextStep(pe)
	case errors.Is(err, offline.ErrNotQueued) && errors.Is(err, outbox.ErrTooLarge):
		e.Fix = "aries cannot reach its server, and this is too long to keep for later: shorten the text and call it again"
	case errors.Is(err, offline.ErrNotQueued):
		// The outbox is the person's to manage, never the agent's (rule
		// 12): the person's fix is in `aries outbox`, which says the same.
		e.Fix = "aries cannot reach its server and could not keep this for later: keep the text, call it again when a call succeeds, and tell the user"
	case errors.As(err, &lost) && lost.retried:
		e.Fix = "aries reconnected and the retry failed too; try again later, and if it persists tell the user" + personFix(pe)
	case errors.As(err, &lost):
		e.Fix = "the connection dropped and the next call reconnects; this write may have applied, so check with show before repeating it"
	case proto.AtConnLimit(err):
		// Only the user can free a connection. The agent learns what
		// waiting costs: its claims lapse, and busy is never queued.
		e.Fix = "the user's other aries sessions hold every connection the server allows them, so this session cannot reach it until one closes. " +
			"Tell the user now: they can close some, or ask the server's operator to raise conns_per_principal. " +
			"Until then, issues you hold go back to open unless renewed within their " + Lease + " lease, and writes are not kept for later; never run an admin command yourself"
	case pe != nil && pe.Code == proto.CodeAuth && strings.HasPrefix(pe.Fix, proto.FixSignIn):
		// The user's sign-in ended, or never was. prompt=login has the
		// provider ask the person again, which an agent driving their
		// browser must not do for them (identity.md §6.7).
		e.Fix = signInFix
	// A failure to connect names its cause, and quotes aries, not the
	// server, for what aries found here (docs/design/setup.md §4 item 6).
	case errors.As(err, &dial) && errors.Is(err, client.ErrNoConfig):
		e.Fix = "no " + client.ConfigFile + " from this directory: stop and tell the user" + relayFix(err, pe)
	case errors.As(err, &dial) && client.NoCredential(err):
		e.Fix = "aries has no credential here: stop and tell the user; " + keysFix + relayFix(err, pe)
	case errors.As(err, &dial) && (client.NotReached(err) || client.Unreachable(err) && !client.FromServer(err)):
		e.Fix = "aries cannot reach the server: tell the user" + relayFix(err, pe)
	case errors.As(err, &dial) && pe != nil && pe.Code == proto.CodeAuth:
		// A key or host key refused. An agent may hold a person's or an
		// admin's key, and keys are the person's to change.
		e.Fix = "aries could not sign in to the server: stop and tell the user; " + keysFix + ", and never run an admin command yourself" + relayFix(err, pe)
	case errors.As(err, &dial) && pe != nil && pe.Code == proto.CodeForbidden:
		// The principal is no member of the project, or was removed or
		// disabled while connected. The server's fix names the admin's
		// command; an agent may hold an admin's key, so it is told
		// outright to leave that to a person.
		e.Fix = "you have no access to this project: stop and tell the user, who must ask one of its admins; never run an admin command yourself" + relayFix(err, pe)
	case errors.As(err, &dial):
		if pe == nil || pe.Fix == "" {
			e.Fix = "tell the user aries cannot connect: check " + client.ConfigFile + " and the network"
		} else {
			e.Fix = "tell the user aries cannot connect" + relayFix(err, pe)
		}
	case pe == nil:
		e.Fix = "retry once; if it fails again, tell the user"
	default:
		e.Fix = nextStep(pe)
	}
	return e
}

// resolveStep is the agent's next step when a resolve of a conflict was
// refused: a person decides a conflict, and an agent proposes (design
// §18.7).
const resolveStep = "resolving a conflict is a person's act at their own terminal: call comment with id, conflict: N, propose: mine, theirs or the new text, and body: why; then tell the user it waits for them to decide with `aries resolve N --accept`; never run aries resolve yourself"

// blockedStep is the agent's next step when start refuses an issue an
// open blocker or a deferral holds back, or a forced start: starting it
// anyway is a person's act, and the agent has no force.
const blockedStep = "this issue waits for the open blockers or the deferral named above, and work built on an unmerged blocker may have to be redone: do not start it or work around it; pick other work with ready, or tell the user it waits for them (a person may start it anyway from their own terminal)"

// archivedStep is the agent's next step when a write is refused because
// the project is archived, and so read-only (decision 103): bringing it
// back is a server admin's, at their own terminal (rule 12).
const archivedStep = "this project is archived and read-only: read it, write nothing to it, and tell the user; only a server admin brings it back, from their own terminal; never run aries admin yourself"

// sendToStep is the agent's next step when send's target is no target,
// or names only its own session.
const sendToStep = "call send with to: another session's id from who, @admins, @coordinators, @harness:NAME, issue:ID or epic:ID"

// sendLostStep is the agent's next step when the connection dropped
// after its message went out: it may have been delivered, and a send
// has no key that would make a second one harmless.
const sendLostStep = "the connection dropped after the message went out, so it may have been delivered: do not send it again; " +
	"an answer comes to your inbox, and if it matters that it arrived, tell the user"

// signInFix is the agent's next step when the user's sign-in at the
// server has ended: the person signs in again, at a terminal.
const signInFix = "the user's sign-in at the server has ended: tell the user to run `aries login` in a terminal; never run it yourself, since signing in is the person's act"

// hangUpFix is the agent's next step when the server closed the
// connection before the SSH handshake.
func hangUpFix() string {
	return "the server hung up before signing in, as sshd does for a while after failed connections: " +
		"do not call aries tools again in a loop, since each attempt can lengthen the wait (aries itself waits " + hangUpWait.String() + " before it dials again); " +
		"carry on with the work you hold and tell the user"
}

// nextStep is the agent's next step after a server refusal. It tells
// refusals apart by their code and the proto.Fix phrase their fix opens
// with (FixNothing is a whole fix, FixEditText an ending). internal/server
// writes those fixes with the same phrases, and its TestFixPhrases fails
// if a fix loses its phrase.
func nextStep(pe *proto.Error) string {
	switch pe.Code {
	case proto.CodeNotFound:
		switch {
		case strings.HasPrefix(pe.Fix, proto.FixSeeBlocked):
			return "nothing is ready: call blocked to see why, or create an issue"
		case strings.HasPrefix(pe.Fix, proto.FixFindMemory):
			return "call recall to find the key and its scope; remember without rev creates it"
		case strings.HasPrefix(pe.Fix, proto.FixFindConflict):
			return "call show on the issue to list its open conflicts and their numbers"
		case strings.HasPrefix(pe.Fix, proto.FixCheckTarget):
			return "no session the target names is at work now: call who to see who is, or comment on the issue instead"
		case strings.HasPrefix(pe.Fix, proto.FixSendTo):
			return "nobody the role names is at work now: call who, and send to a session id instead; granting the role is a person's act"
		case strings.HasPrefix(pe.Fix, proto.FixSubscribe):
			return "no such issue: check the id with show, then call inbox again"
		}
		return "find the id with list or ready"
	case proto.CodeConflict:
		switch {
		case strings.HasPrefix(pe.Fix, proto.FixTakeNext):
			return "call start with the next ready id named above"
		case strings.HasPrefix(pe.Fix, proto.FixTakeOver):
			return "another session of yours holds it: call start with take: true only if the user says that session has stopped; otherwise pick other work"
		case strings.HasPrefix(pe.Fix, proto.FixCourtesy):
			return "a live session of yours in another harness holds it: do not take it; tell the user" + personFix(pe)
		case strings.HasPrefix(pe.Fix, proto.FixClaimLost):
			return "your claim was taken: stop work on it; tell the user" + personFix(pe)
		case strings.HasPrefix(pe.Fix, proto.FixLeaveIt):
			return "someone else holds this issue: pick other work with start, or tell the user if it must move"
		case strings.HasPrefix(pe.Fix, proto.FixReread):
			return "call show for the current rev, then retry with that rev if your change still applies"
		case strings.HasPrefix(pe.Fix, proto.FixRecall):
			return "call recall with the key and scope for its body and rev, merge your change into it, then remember again with that rev"
		}
		return "retry"
	case proto.CodeExists:
		return "omit id to have one generated, or call show on the existing issue"
	case proto.CodeCycle:
		if strings.HasPrefix(pe.Fix, proto.FixNothing) {
			return "nothing to do: a parent waits on its open children, and is not ready until they close"
		}
		return "remove an edge with dep (action rm), or choose another parent"
	case proto.CodeInvalid:
		switch {
		case strings.HasPrefix(pe.Fix, proto.FixReopen):
			return "call reopen first"
		case strings.HasPrefix(pe.Fix, proto.FixStart):
			return "call start to take it; update cannot set in_progress"
		case strings.HasPrefix(pe.Fix, proto.FixRelease):
			return "it is claimed: call finish or handoff with release: true first if it is yours; otherwise leave it"
		case pe.Fix == proto.FixNothing:
			return "nothing to do"
		case strings.HasPrefix(pe.Fix, proto.FixUpgrade):
			return "tell the user" + personFix(pe)
		// FixMessageSecret opens with FixSecret's words, so it is read
		// first.
		case strings.HasPrefix(pe.Fix, proto.FixMessageSecret):
			return "never send a secret: send the rest, naming where the secret is kept (a vault path or an environment variable) instead"
		case strings.HasPrefix(pe.Fix, proto.FixShorten):
			return "shorten the text and call send again"
		case strings.HasPrefix(pe.Fix, proto.FixSendFewer):
			return "the target names more sessions than one message may reach: send to a narrower one, such as a session id from who"
		case strings.HasPrefix(pe.Fix, proto.FixSendTo), strings.HasPrefix(pe.Fix, proto.FixSendOther):
			return sendToStep
		case strings.HasPrefix(pe.Fix, proto.FixSubscribe):
			return "a topic is issue:ID or epic:ID, epic: only for an epic: correct it and call inbox again"
		case strings.HasPrefix(pe.Fix, proto.FixUnsubscribe):
			return "call inbox with unsub for topics you no longer need, then sub again"
		case strings.HasPrefix(pe.Fix, proto.FixReconnect):
			return "the server dropped this session after a long quiet spell, and its topics with it: tell the user to restart aries mcp, which registers it again, then call inbox again"
		case strings.HasPrefix(pe.Fix, proto.FixSecret):
			return "never store a secret: remember the rest, naming where the secret is kept (a vault path or an environment variable) instead"
		case strings.HasPrefix(pe.Fix, proto.FixForgetSome):
			return "call forget on memories that no longer hold, or tell the user" + personFix(pe)
		case strings.HasPrefix(pe.Fix, proto.FixGate):
			return "a gate holds this until a person passes it: do not work around it; pick other work with ready, or tell the user it waits for the approvers named above"
		case strings.HasPrefix(pe.Fix, proto.FixBlocked):
			return blockedStep
		case strings.HasPrefix(pe.Fix, proto.FixGateAdd):
			return "call gate with action add to hold an issue back; create and update do not make gates, and a gate takes no parent: put the gate on the issue it holds, which holds that issue's children too"
		}
		return "correct the arguments and retry"
	case proto.CodeAcceptance:
		if strings.HasSuffix(pe.Fix, proto.FixEditText) {
			return "the edit drops open acceptance items: keep them in the text, or tell the user they must be ticked or waived first"
		}
		if strings.HasPrefix(pe.Fix, proto.FixReview) {
			return "do not call finish again now: a review is a person's act at their own terminal; tell the user the issue waits for the approvers named above, hand off with state: done if you stop, and never run aries gate yourself"
		}
		if strings.HasPrefix(pe.Fix, proto.FixChildren) {
			return "do not call finish or close again now: the issue waits on its open children named above; finish them first, or hand off with state: done and say so in the note; the last child's close closes it once its check passed"
		}
		if strings.HasPrefix(pe.Fix, proto.FixLand) {
			return "do not call finish again now: call handoff with state: done, the pull request's link in the note and ticked: [the items you met] (waived: {number: reason} for the rest); the check's pass then closes the issue, or, if items are still open, your inbox says so and finish with them ticked closes it"
		}
		return "call finish with ticked: [numbers met] and waived: {number: reason} for the rest; show lists the items"
	case proto.CodeForbidden:
		if strings.HasPrefix(pe.Fix, proto.FixOrgMemory) {
			return "tell the user an org admin records organization memory with `aries admin memory set` from their own terminal; never run `aries admin` yourself"
		}
		if strings.HasPrefix(pe.Fix, proto.FixGate) {
			return "passing a gate is a person's act at their own terminal: tell the user it waits for the approvers named above; never run aries gate yourself"
		}
		if strings.HasPrefix(pe.Fix, proto.FixArchived) {
			return archivedStep
		}
		// FixForce and FixResolve open with FixAsk's "ask ", so they are
		// read first.
		if strings.HasPrefix(pe.Fix, proto.FixForce) {
			return blockedStep
		}
		if strings.HasPrefix(pe.Fix, proto.FixResolve) || strings.HasPrefix(pe.Fix, proto.FixResolveYourself) {
			return resolveStep
		}
		if strings.HasPrefix(pe.Fix, proto.FixAsk) {
			return "someone else holds this issue: do not change it; leave a comment, pick other work with start, or tell the user"
		}
		return "this is for an aries admin: tell the user"
	case proto.CodeUnavailable:
		return "retry once; if it fails again, tell the user" + personFix(pe) + requestID(pe)
	case proto.CodeBusy:
		if strings.HasPrefix(pe.Fix, proto.FixSendLater) {
			return "you have sent as many messages as the server allows in an hour: do not send again now; comment on the issue instead, or tell the user" + personFix(pe)
		}
		return "the server is limiting your requests: wait a few seconds, then retry once; if it is refused again, tell the user" + personFix(pe)
	}
	return "tell the user" + personFix(pe)
}

// requestID has the agent pass on the id the server gave a request it
// failed: the server's log has the cause under it. The id is the
// server's text, so it is repeated only in the shape the server makes
// it, 16 hex digits, which can say nothing else.
func requestID(pe *proto.Error) string {
	if len(pe.Req) != 16 || strings.Trim(pe.Req, "0123456789abcdef") != "" {
		return ""
	}
	return "; give the user the request id " + pe.Req
}

// keysFix keeps an agent's hands off the credential, which is the
// person's (docs/design/setup.md §3.1).
const keysFix = "never change " + client.EnvKeyFile + ", " + client.EnvPrivateKey + ", key: or your keys yourself"

// personFix relays the server's fix for the user, quoted.
func personFix(pe *proto.Error) string {
	if pe == nil || pe.Fix == "" {
		return ": aries cannot reach its server"
	}
	return ", quoting the server: " + safetext.From(pe.Fix).Quote()
}

// relayFix relays err's fix for the user, quoted, saying whose words it
// is: the server's for its refusal of the handshake and for its answers
// on a connection, and aries's for every other failure to connect, which
// aries found on this machine with no word from the server.
func relayFix(err error, pe *proto.Error) string {
	var dial *dialError
	if pe == nil || pe.Fix == "" || !errors.As(err, &dial) || client.FromServer(err) {
		return personFix(pe)
	}
	return ", quoting aries: " + safetext.From(pe.Fix).Quote()
}
