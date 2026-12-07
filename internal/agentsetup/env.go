package agentsetup

import (
	"errors"
	"slices"
	"strings"
)

// AgentEnvVar is the marker setup sets, to the harness's name, in the
// static environment a harness gives the shell commands its agent runs
// (client.AgentEnv): aries run by such a command is then an agent's
// session, never the session cli, a person's, even in a harness that
// gives its commands no session id. Only Codex, of the harnesses setup
// supports, has such a setting that setup can edit: its config's
// [shell_environment_policy] table, whose set table every command it runs
// gets. Codex also sets CODEX_THREAD_ID, which aries reads first; the
// marker covers a Codex that does not.
const AgentEnvVar = "ARIES_AGENT"

// agentEnvTable is the table of Codex's config that holds AgentEnvVar.
var agentEnvTable = []string{"shell_environment_policy", "set"}

// agentEnvLine is the key/value pair setup writes.
func agentEnvLine(harness string) string { return AgentEnvVar + " = " + tomlString(harness) }

// agentEnvSnippet is the marker on its own, to paste by hand.
func agentEnvSnippet(harness string) string {
	return "[" + strings.Join(agentEnvTable, ".") + "]\n" + agentEnvLine(harness) + "\n"
}

// agentEnvAt is where AgentEnvVar is, or would go, in a Codex config.
type agentEnvAt struct {
	items []tomlItem
	// table is the index of the [shell_environment_policy.set] header,
	// and pair that of AgentEnvVar's pair in it; -1 when there is none.
	table, pair int
	// insert is the offset a new pair goes at: past the table's last
	// pair, or its header.
	insert int
}

// findAgentEnv scans content for agentEnvTable. It refuses the table
// defined in a form it does not edit: as an inline table or by dotted
// keys, its own or its parent's, or twice.
func findAgentEnv(content []byte) (agentEnvAt, error) {
	items, err := scanTOML(content)
	if err != nil {
		return agentEnvAt{}, err
	}
	at := agentEnvAt{items: items, table: -1, pair: -1}
	var cur []string
	for i, it := range items {
		switch it.kind {
		case tomlHeader:
			cur = it.path
			if !hasPrefix(it.path, agentEnvTable) && !slices.Equal(it.path, agentEnvTable[:1]) {
				continue
			}
			if it.array {
				return agentEnvAt{}, errors.New("shell_environment_policy is an array of tables; add " + AgentEnvVar + " to its set table by hand")
			}
			if !slices.Equal(it.path, agentEnvTable) {
				continue
			}
			if at.table >= 0 {
				return agentEnvAt{}, errors.New("[shell_environment_policy.set] is defined twice")
			}
			at.table, at.insert = i, it.end
		case tomlPair:
			if !hasPrefix(it.path, agentEnvTable) && !slices.Equal(it.path, agentEnvTable[:1]) {
				continue
			}
			if !slices.Equal(cur, agentEnvTable) || len(it.path) != len(agentEnvTable)+1 {
				return agentEnvAt{}, errors.New("shell_environment_policy's set is an inline table or dotted keys; make it a [shell_environment_policy.set] table, or add " + AgentEnvVar + " to it by hand")
			}
			at.insert = it.end
			if it.path[len(agentEnvTable)] == AgentEnvVar {
				at.pair = i
			}
		}
	}
	return at, nil
}

// hasPrefix reports whether path begins with prefix.
func hasPrefix(path, prefix []string) bool {
	return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
}

// applyAgentEnvTOML sets AgentEnvVar to harness in content: in place of
// the pair it has, else after the last pair of its table, else in a new
// table at the end after a blank line.
func applyAgentEnvTOML(content []byte, harness string) ([]byte, error) {
	at, err := findAgentEnv(content)
	if err != nil {
		return nil, err
	}
	line := agentEnvLine(harness) + "\n"
	s := string(content)
	switch {
	case at.pair >= 0:
		p := at.items[at.pair]
		return []byte(s[:p.start] + line + s[p.end:]), nil
	case at.table >= 0:
		before := s[:at.insert]
		if !strings.HasSuffix(before, "\n") {
			before += "\n"
		}
		return []byte(before + line + s[at.insert:]), nil
	}
	if t := strings.TrimRight(s, "\r\n \t"); t != "" {
		return []byte(t + "\n\n" + agentEnvSnippet(harness)), nil
	}
	return []byte(agentEnvSnippet(harness)), nil
}

// applyAgentEnv is [Target.Apply] for KindEnv.
func applyAgentEnv(content []byte, harness string) ([]byte, Result, error) {
	out, err := applyAgentEnvTOML(content, harness)
	if err != nil {
		return nil, Unchanged, err
	}
	if string(out) == string(content) {
		return content, Unchanged, nil
	}
	if at, _ := findAgentEnv(content); at.pair >= 0 {
		return out, Updated, nil
	}
	return out, Added, nil
}

// removeAgentEnv takes AgentEnvVar out of content, and its table's
// header too when the table holds nothing else, with the blank lines
// after it. What ended the file takes the blank lines before it too, so
// the file ends in one newline, or is empty.
func removeAgentEnv(content []byte) ([]byte, Result, error) {
	at, err := findAgentEnv(content)
	if err != nil || at.pair < 0 {
		return content, Unchanged, err
	}
	p := at.items[at.pair]
	start, end := p.start, p.end
	h := at.items[at.table]
	empty := true
	last := h.end
	for i, it := range at.items[at.table+1:] {
		if it.kind == tomlHeader {
			break
		}
		if at.table+1+i != at.pair && it.kind != tomlBlank {
			empty = false
			break
		}
		last = it.end
	}
	if empty {
		start, end = h.start, last
	}
	s := string(content[:start]) + string(content[end:])
	if end == len(content) {
		// What was taken ended the file: so do the blank lines before it.
		if s = strings.TrimRight(s, "\r\n \t"); s != "" {
			s += "\n"
		}
	}
	if s == "" {
		return nil, Removed, nil
	}
	return []byte(s), Removed, nil
}
