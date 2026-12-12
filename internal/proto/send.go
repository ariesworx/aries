package proto

// Messages (docs/design/messages.md; protocol 14).
const (
	OpSend = "send" // SendArgs → SendResult
)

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
// sessions it reached.
type SendResult struct {
	ID         int64 `json:"id"`
	Recipients int   `json:"recipients"`
}
