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
	// EventKeyExchangeClassical: a project's server negotiated no
	// post-quantum key exchange, logged once a process for each project
	// (docs/design/pqc.md §5.3).
	EventKeyExchangeClassical = "relay.key_exchange.classical"
	// EventReceiverKeyExchangeAny: the receiver's key_exchange is any, warned
	// at start (docs/design/pqc.md §5.3).
	EventReceiverKeyExchangeAny = "relay.receiver.key_exchange_any"
)
