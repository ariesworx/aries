package server

import (
	"fmt"

	"github.com/ariesworx/aries/internal/handle"
)

// What the server stores for the machine a client names (design §17.7,
// exit criterion I4). A machine's name often holds a person's
// (alices-macbook), and the event log is kept for good, so by default
// it keeps a stand-in.
const (
	// RecordMachineName stores the machine as the client gave it.
	RecordMachineName = "name"
	// RecordMachineHash stores m_ and 16 hex digits, an HMAC of the
	// name under telemetry's principals_key in a domain of its own, so
	// that one machine's events still go together. Without the key it
	// stores what RecordMachineOff does, never the name.
	RecordMachineHash = "hash"
	// RecordMachineOff stores [MachineUnrecorded] for every machine.
	RecordMachineOff = "off"
)

// MachineUnrecorded is the machine stored under record_machine: off,
// and under hash while the server has no key: the word a client that
// names no machine is given too, so that nothing about the machine is
// kept.
const MachineUnrecorded = "unknown"

// validRecordMachine reports whether v is a record_machine mode.
func validRecordMachine(v string) bool {
	switch v {
	case RecordMachineName, RecordMachineHash, RecordMachineOff:
		return true
	}
	return false
}

// MachineRecorder is what a migration makes of a machine name a schema
// kept from before record_machine (store.Options.RecordMachine), under
// mode: the name, hash's stand-in, or off's [MachineUnrecorded]. hash
// makes a machine's stand-in and reports false when there is no key;
// noKey says why, for the refusal. Unlike a handshake, which keeps
// nothing when there is no key, the migration refuses: what it writes it
// writes once, and the operator can make the key and start again.
func MachineRecorder(mode string, hash func(string) (handle.Handle, bool), noKey func() string) func(string) (string, error) {
	return func(name string) (string, error) {
		switch mode {
		case RecordMachineName:
			return name, nil
		case RecordMachineOff:
			return MachineUnrecorded, nil
		}
		if h, ok := hash(name); ok {
			return h.String(), nil
		}
		return "", fmt.Errorf("record_machine is hash, and the machine names stored before this release cannot be hashed: %s; "+
			"fix: let ariesd make or read the key at telemetry: principals_key: (docs/server.md, Traces), or set record_machine: name or off, then start ariesd again",
			noKey())
	}
}

// recordMachine is what the server stores for the machine a client
// named, under Config.RecordMachine. The caller has checked the name
// with validActorPart. The empty mode, a Config's zero value, is name,
// so that a test's server keeps what it is given; ariesd serve's
// default is hash (Settings.RecordMachine).
func (s *Server) recordMachine(name string) string {
	if name == MachineUnrecorded {
		// A client that named no machine, or one that could not be
		// kept: it says nothing, and a stand-in of it would say less.
		return name
	}
	switch s.cfg.RecordMachine {
	case RecordMachineHash:
		if h, ok := s.cfg.Telemetry.MachineHandle(name); ok {
			return h.String()
		}
		return MachineUnrecorded
	case RecordMachineOff:
		return MachineUnrecorded
	}
	return name
}
