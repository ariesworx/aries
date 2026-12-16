package server

import (
	"fmt"
	"maps"
	"slices"

	"github.com/ariesworx/aries/internal/store"
)

// resolveKinds checks the kinds: setting and keeps it: on a server of
// one project only, each name a principal's that is not reserved, each
// kind person, agent or service.
func (s *Settings) resolveKinds(kinds map[string]string) error {
	if len(kinds) == 0 {
		return nil
	}
	if s.ControlSchema != "" {
		return fmt.Errorf("kinds: is for a server of one project; fix: remove it, and set each principal's kind with `aries admin principal set NAME --kind KIND`, which the control store keeps")
	}
	for _, name := range slices.Sorted(maps.Keys(kinds)) {
		if !PrincipalPattern.MatchString(name) || store.Reserved(name) {
			return fmt.Errorf("kinds: %q is not a principal name, or is reserved for the server; fix: name each principal as its key's line in authorized_keys does", name)
		}
		switch store.PrincipalKind(kinds[name]) {
		case store.KindPerson, store.KindAgent, store.KindService:
		default:
			return fmt.Errorf("kinds: kind %q of %s is not %s, %s or %s; fix: give each principal one of them", kinds[name], name,
				store.KindPerson, store.KindAgent, store.KindService)
		}
	}
	s.Kinds = kinds
	return nil
}

// resolveCoordinators takes the coordinators: list, of principal names,
// on a server of one project alone.
func (s *Settings) resolveCoordinators(names []string) error {
	if len(names) == 0 {
		return nil
	}
	if s.ControlSchema != "" {
		return fmt.Errorf("coordinators: is for a server of one project; fix: remove it, and grant the role with `aries admin coordinator grant NAME`, which the control store keeps")
	}
	for _, name := range names {
		if !PrincipalPattern.MatchString(name) || store.Reserved(name) {
			return fmt.Errorf("coordinators: %q is not a principal name, or is reserved for the server; fix: name each principal as its key's line in authorized_keys does", name)
		}
	}
	s.Coordinators = slices.Clone(names)
	return nil
}

// PrincipalKinds is the kinds: setting as the server takes it
// ([Config.Kinds]); nil when it is not set.
func (s Settings) PrincipalKinds() map[string]store.PrincipalKind {
	if len(s.Kinds) == 0 {
		return nil
	}
	out := make(map[string]store.PrincipalKind, len(s.Kinds))
	for name, k := range s.Kinds {
		out[name] = store.PrincipalKind(k)
	}
	return out
}

// knownKind is principal name's kind as the server keeps it, for a
// reader: the control store's, or that kinds: names; "" where neither
// names one (a server of one project without kinds:, a principal with no
// row, such as a server admin of the config file). Unlike actorKind it
// guesses no kind, for a reader takes "" to mean the server does not
// say.
func (s *Server) knownKind(name string) string {
	switch {
	case s.cfg.Control != nil:
		if k, ok := s.cfg.Control.Kind(name); ok {
			return string(k)
		}
	case len(s.cfg.Kinds) > 0:
		return string(s.cfg.Kinds[name])
	}
	return ""
}

// actorKind is the kind the server gives principal name's requests: the
// control store's on a server of many projects ([Server.principalKind]);
// on a server of one project with kinds ([Config.Kinds]), the kind they
// name, else [store.KindUnset]; and otherwise none, which the store
// takes for a person.
func (s *Server) actorKind(name string) store.PrincipalKind {
	switch {
	case s.cfg.Control != nil:
		return s.principalKind(name)
	case len(s.cfg.Kinds) > 0:
		if k, ok := s.cfg.Kinds[name]; ok {
			return k
		}
		return store.KindUnset
	}
	return ""
}
