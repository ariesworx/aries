package relay

// Events of the relay's log: each line's "event" field.
const (
	EventStart           = "relay.start"
	EventStop            = "relay.stop"
	EventCursorAhead     = "relay.cursor_ahead"
	EventCursorMoves     = "relay.cursor_moves"
	EventEpochNew        = "relay.epoch_new"
	EventReadFailed      = "relay.read.failed"
	EventReadRecovered   = "relay.read.recovered"
	EventPublishFailed   = "relay.publish.failed"
	EventReceiverRefused = "relay.receiver.refused"
)
