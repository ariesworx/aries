package merges

import "github.com/ariesworx/aries/internal/forge"

// Area is a part of the floor: what it is, and the paths that hold it.
type Area struct {
	Role  string
	Paths []string
}

// File is where the rule lives in a repository, read from the default
// branch.
const File = ".aries/merges.yaml"

// Floor is the product's floor (docs/design/merges.md §5, decision 4):
// the paths no class lifts, held for every project whatever its rule
// says. A rule may add to it (its floor: list) and never shorten it.
// The CI and dependency areas hold every known forge's paths, whatever
// the forge setting says (docs/design/forge.md §4): a repository may
// carry another forge's files, and a setting an agent can edit must not
// lift them.
var Floor = []Area{
	{"releases and signing", []string{
		"internal/release/**",
		"internal/tools/releasekey/**",
		"internal/tools/releaseindex/**",
		"RELEASING.md",
		"CHANGELOG.md",
		"docs/releases/**",
		"install*.sh",
	}},
	{"CI workflows", forge.CIPaths()},
	{"dependency files", append([]string{
		"**/go.mod",
		"**/go.sum",
		"deps.allow",
	}, forge.DependencyPaths()...)},
	{"what agents may run", []string{
		".aries/guard.yaml",
		".aries/brief.txt",
		".aries/models.yaml",
		".claude/settings*.json",
		".codex/config.toml",
		".gemini/settings.json",
	}},
	{"the merge rule", []string{File}},
}
