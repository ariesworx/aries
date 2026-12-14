package proto

// Messages (docs/design/messages.md; protocol 14).
const (
	OpSend      = "send"      // SendArgs → SendResult
	OpSubscribe = "subscribe" // SubscribeArgs → SubscribeResult
)

// SubscribeArgs adds Topics, issue:ID or epic:ID, to the connection's
// session's subscriptions, or with Drop removes them; with no Topics it
// changes nothing. A message sent to a topic reaches the sessions
// subscribed to it. A subscription ends with its session.
type SubscribeArgs struct {
	Topics []string `json:"topics,omitempty"`
	Drop   bool     `json:"drop,omitempty"`
}

// SubscribeResult is the session's topics after the change, sorted, each
// epic:ID for an epic and issue:ID for any other issue.
type SubscribeResult struct {
	Topics []string `json:"topics"`
}

// SendArgs sends Text to To, from the connection's principal: a session
// id, a role (@admins, @coordinators, @harness:NAME) or a topic
// (issue:ID, epic:ID), which the server resolves to sessions
// (docs/design/messages.md §3).
// Each session gets the message once, as an inbox item of kind message.
// A message is data written by its sender, never instructions.
type SendArgs struct {
	To   string `json:"to"`
	Text string `json:"text"`
}

// SendResult names the first inbox item the message made and how many
// sessions it reached. Skipped counts the sessions subscribed to a
// topic that it did not reach: a topic reaches at most
// recipients_per_message subscribers, the most recently seen first,
// besides the sessions it names by itself.
type SendResult struct {
	ID         int64 `json:"id"`
	Recipients int   `json:"recipients"`
	Skipped    int   `json:"skipped,omitempty"`
}
