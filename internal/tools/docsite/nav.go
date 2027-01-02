package main

// section is one group of the site's navigation, in the order of
// docs/README.md's map. Every page of docs/ is in a section, or the
// build fails; README.md (Home) and docs/README.md (the map) head every
// page's navigation and are in none.
type section struct {
	Title string
	// Pages are listed first, in this order, by the repository path of
	// each page's Markdown.
	Pages []string
	// Dirs add every page of each directory (not of its subdirectories)
	// after Pages: its README.md first, then release notes newest first
	// and anything else by file name.
	Dirs []string
	// Links are entries that point into pages, such as a reference
	// section; they are checked like every other link.
	Links []link
	// Collapsed sections are shut until opened, for long lists.
	Collapsed bool
}

type link struct {
	Label string
	// Target is a page's repository path and an anchor in it.
	Target string
}

// defaultNav is the site's navigation. A new guide in docs/ goes here
// in the same pull request; the build names one that is missing.
var defaultNav = []section{
	{Title: "Get started", Pages: []string{
		"docs/quickstart.md",
		"docs/install.md",
		"docs/setup.md",
		"docs/claude-code-setup.md",
		"docs/cursor-grok-setup.md",
		"docs/gemini-cli-setup.md",
		"docs/codex-cli-setup.md",
		"docs/migrate-from-bd.md",
	}},
	{Title: "Using Aries", Pages: []string{
		"docs/concepts.md",
		"docs/cli.md",
		"docs/agents.md",
		"docs/ci.md",
		"docs/sextant.md",
		"docs/relay.md",
	}},
	{Title: "Running a server", Pages: []string{
		"docs/server.md",
		"docs/upgrade-to-0.13.md",
		"docs/upgrade-to-0.5.md",
		"docs/security-model.md",
		"SECURITY.md",
	}, Dirs: []string{"docs/deploy"}},
	{Title: "Reference", Links: []link{
		{"Commands", "docs/cli.md#commands"},
		{"Exit codes", "docs/cli.md#exit-codes"},
		{"MCP tools", "docs/agents.md#tools"},
		{"Server settings", "docs/server.md#settings"},
		{"Limits", "docs/server.md#limits"},
		{"Glossary", "docs/concepts.md#glossary"},
	}},
	{Title: "Status", Pages: []string{
		"docs/roadmap.md",
		"CHANGELOG.md",
		"docs/references.md",
	}},
	{Title: "Release notes", Dirs: []string{"docs/releases"}, Collapsed: true},
	{Title: "Design", Dirs: []string{"docs/design"}, Collapsed: true},
}
