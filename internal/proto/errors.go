package proto

// Code classifies an error for programs. People read Message and Fix.
type Code string

// Error codes.
const (
	// CodeNotFound: the issue (or other target) does not exist.
	CodeNotFound Code = "not_found"
	// CodeConflict: the target changed since the revision the caller read.
	CodeConflict Code = "conflict"
	// CodeExists: an issue with that ID already exists.
	CodeExists Code = "exists"
	// CodeCycle: the change would create a dependency cycle.
	CodeCycle Code = "cycle"
	// CodeInvalid: the request failed validation.
	CodeInvalid Code = "invalid"
	// CodeAcceptance: close or finish was refused because acceptance
	// items are neither ticked nor waived, or an update would drop such
	// items from the text.
	CodeAcceptance Code = "acceptance"
	// CodeForbidden: the caller may not make this change: another
	// principal holds the issue, or the change is for admins.
	CodeForbidden Code = "forbidden"
	// CodeUnavailable: the server, or the daemon behind it, cannot serve
	// the request now.
	CodeUnavailable Code = "unavailable"
	// CodeVersion: the client's protocol version is outside the server's
	// range.
	CodeVersion Code = "version"
	// CodeAuth: SSH authentication failed, or the server's host key does
	// not match the pinned one.
	CodeAuth Code = "auth"
	// CodeBusy: the caller reached one of the server's limits on
	// connections or writes; the fix says how long to wait.
	CodeBusy Code = "busy"
	// CodeStale: the request's idempotency key was used longer ago than
	// the server keeps a key's result: its request was applied then, and
	// this one is not. An
	// outbox gives the same code to an entry it kept past that age and
	// did not send.
	CodeStale Code = "stale"
)

// Error is a typed, one-line error. Message names the cause; Fix names the
// next action (design §12 item 5).
type Error struct {
	Code    Code   `json:"c"`
	Message string `json:"m"`
	Fix     string `json:"fix,omitempty"`
	// Req is the id the server gave the request it refuses: every line
	// of the server's log about the request has it, so a report that
	// quotes it finds them (design §16.4). It is a result field: a
	// server that predates it sends none, and a client that does
	// ignores it.
	Req string `json:"req,omitempty"`
}

// Error returns Message, followed by "; " and Fix when there is one.
func (e *Error) Error() string {
	if e.Fix == "" {
		return e.Message
	}
	return e.Message + "; " + e.Fix
}

// Errf returns an Error with code, fix and msg. Despite its name it does
// not format: callers build msg, and fix, with [fmt.Sprintf].
func Errf(code Code, fix, msg string) *Error {
	return &Error{Code: code, Message: msg, Fix: fix}
}

// Fix phrases. aries mcp tells some refusals apart by their code and the
// phrase their fix opens with, and turns each into an agent's next step
// (internal/mcpserver). The server writes those fixes with these phrases,
// so the two cannot drift apart. They are wire text that released clients
// match too, so keep each as it is. FixNothing is a whole fix, and
// FixEditText the end of one.
const (
	// FixSeeBlocked: not_found, nothing is ready to start.
	FixSeeBlocked = "see what holds work back"
	// FixTakeNext: conflict, another principal holds the issue; the next
	// ready one is named.
	FixTakeNext = "take that one"
	// FixTakeOver: conflict, another session of the caller's principal
	// holds the issue.
	FixTakeOver = "take it over"
	// FixCourtesy: conflict, a live session of the caller holds the
	// issue under another harness. The fix names that session.
	FixCourtesy = "leave that live session"
	// FixClaimLost: conflict, this session's claim was taken by a live
	// session of another harness. The fix names the taker.
	FixClaimLost = "your claim was taken by"
	// FixLeaveIt: conflict, another principal holds the issue, and nothing
	// else is ready.
	FixLeaveIt = "leave it to"
	// FixReread: conflict, the issue changed since the caller's rev.
	FixReread = "re-read"
	// FixReopen: invalid, the issue is closed.
	FixReopen = "reopen"
	// FixStart: invalid, update cannot set in_progress; start does.
	FixStart = "take it with"
	// FixRelease: invalid, a status or assignee change to a claimed issue.
	FixRelease = "finish it, or let it go"
	// FixNothing: invalid, the whole fix when the issue is already as
	// asked.
	FixNothing = "nothing to do"
	// FixUpgrade: invalid, the request does not fit this server's
	// protocol, such as an unknown operation or argument.
	FixUpgrade = "upgrade"
	// FixEditText: acceptance, the end of the fix when an edit drops
	// acceptance items still open.
	FixEditText = "then edit the text"
	// FixAsk: forbidden, another principal holds the issue, whom the fix
	// asks.
	FixAsk = "ask "
	// FixRecall: conflict, a memory exists or changed since the caller's
	// rev; the fix names the stored rev.
	FixRecall = "recall it"
	// FixFindMemory: not_found, no memory has the key in the scope.
	FixFindMemory = "find the key"
	// FixFindConflict: not_found, no conflict has the number.
	FixFindConflict = "find the conflict's number"
	// FixSecret: invalid, a memory looks like it holds a secret.
	FixSecret = "remove the secret"
	// FixForgetSome: invalid, the caller holds as many memories in the
	// scope as the server allows.
	FixForgetSome = "forget memories"
	// FixGate: invalid or forbidden, a gate holds the issue, or the
	// change is a gate's approvers' or a person's to make; the fix names
	// who.
	FixGate = "wait for"
	// FixBlocked: invalid, a start by id of an issue an open blocker or
	// a deferral holds back; the fix names the blockers.
	FixBlocked = "start what is ready"
	// FixForce: forbidden, a forced start from a session other than
	// cli, or by a principal whose kind is not a person's.
	FixForce = "ask a person to start it"
	// FixResolve: forbidden, a resolve of a conflict by a principal whose
	// kind is not a person's: a person decides, and an agent proposes
	// (design §18.7). It opens with FixAsk's "ask ", so aries mcp reads
	// it first.
	FixResolve = "ask a person to resolve it"
	// FixResolveYourself: forbidden, a resolve of a conflict by a person
	// from a session other than cli: they run it in their own terminal,
	// and an agent in that session proposes instead.
	FixResolveYourself = "resolve it yourself"
	// FixGateAdd: invalid, an issue is made a gate only by gate add, or
	// a gate was given a parent, which it never has: the gate goes on the
	// issue it should hold.
	FixGateAdd = "add a gate with"
	// FixLand: acceptance, a check the issue's workflow requires has not
	// passed (design §21.5): the work is handed off done, and the
	// check's pass closes it.
	FixLand = "hand it off"
	// FixReview: acceptance, a review the issue's workflow requires has
	// not passed (design §21.6): a person passes its gate at their own
	// terminal, and then the issue can be finished.
	FixReview = "ask a person to review"
	// FixChildren: acceptance, a parent waits on its open children at
	// every close, forced or not: they close first, and the last one's
	// close runs the closing pass on the parent. The fix names them.
	FixChildren = "close its open children first"
	// FixSignIn: auth, the caller's sign-in ended, was ended, or does
	// not check out: the person signs in again, at a terminal.
	FixSignIn = "run `aries login`"
	// FixOrgMemory: forbidden, an organization memory is recorded by an
	// org admin or a server admin, from their own terminal. aries mcp
	// rewords a fix that opens with this so the agent tells the user
	// and does not run the admin command itself.
	FixOrgMemory = "an org admin records organization memory"
	// FixArchived: forbidden, the project is archived and read-only
	// (decision 103); a server admin activates it again. aries mcp
	// rewords a fix that opens with this so the agent reads, writes
	// nothing and tells the user, and never runs the admin command.
	FixArchived = "read and export it as it is"
	// FixShorten: invalid, a message is longer than message_bytes.
	FixShorten = "shorten the message"
	// FixMessageSecret: invalid, a message looks like it holds a secret.
	// It opens with FixSecret's words, so aries mcp reads it first.
	FixMessageSecret = "remove the secret from the message"
	// FixSendTo: invalid, a message's target is no target; not_found, the
	// role @coordinators names no session at work.
	FixSendTo = "send to a session id"
	// FixSendOther: invalid, a message's target names only the sender's
	// own session.
	FixSendOther = "send to another session"
	// FixSendFewer: invalid, a message's target names more sessions than
	// one message may reach.
	FixSendFewer = "send to fewer sessions"
	// FixCheckTarget: not_found, a message's target names no session at
	// work now.
	FixCheckTarget = "check the target"
	// FixSendLater: busy, the sender's principal sent as many messages
	// as messages_per_hour allows.
	FixSendLater = "send it later"
	// FixSubscribe: invalid, a topic is not issue:ID or epic:ID;
	// not_found, the topic's issue does not exist.
	FixSubscribe = "name a topic"
	// FixUnsubscribe: invalid, the session would hold more subscriptions
	// than subscriptions_per_session.
	FixUnsubscribe = "drop topics"
	// FixReconnect: invalid, the session is not in the project's agents
	// registry (dropped after a long quiet spell), which only a new
	// connection's hello puts it back in.
	FixReconnect = "reconnect"
)
