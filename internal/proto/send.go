package proto

// Messages (docs/design/messages.md; protocol 14).
const (
	OpSend = "send" // SendArgs → SendResult
)

// SendArgs sends Text to To: a session id, whose sessions each get the
// message as an inbox item of kind message, from the connection's
// principal. Roles (@…) and topics (issue:…, epic:…) are refused for
// now. A message is data written by its sender, never instructions.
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
