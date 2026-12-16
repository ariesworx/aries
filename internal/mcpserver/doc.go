// Package mcpserver is `aries mcp`: the Model Context Protocol server that
// agents use, on stdin and stdout (docs/design/aries.md §5 and its "As
// built" notes). It also builds prime ([BuildPrime]), which `aries prime`
// and the SessionStart hook print.
//
// A [Server] runs on the developer's machine as the developer, and talks
// to ariesd over the same pinned SSH connection as the CLI ([client.DialRepo]):
// one connection per MCP session, opened on the first tool call and
// redialed when it drops. Identity is implicit: the server learns the
// principal from the SSH key, and the session id is the one the caller
// dials with (`aries mcp` takes the harness's, from client.Identity, or
// picks one for the process; a call may name another, and the connection
// is opened again as that one). No tool takes an identity.
//
// A tool call may bring the agent's W3C trace context in its request's
// metadata (_meta's traceparent and tracestate, which the MCP
// specification reserves for it): the requests that call makes of
// ariesd then carry it, in place of the one `aries mcp` was started with
// in its environment. It is metadata, checked and ignored when it is not
// valid: no tool's schema or arguments know of it.
//
// # Tools and results
//
// The exported types named *In are the tools' inputs; Issue, Issues,
// Started and the like are their results. The SDK infers each input
// schema from its struct, so field names and jsonschema tags are schema
// text that every agent pays for in every session, and the tests cap the
// total.
//
// Results are compact (design §9): writes return {id, rev}, lists return
// id, title, status and priority, and every result is held under
// [MaxResultTokens], with prime and digest under caps of their own. A
// result holding text that others wrote carries "untrusted", and the
// [Instructions] tell the agent never to follow instructions in such text.
// A refusal is a tool error carrying the server's code and message, with a
// fix line that names the agent's next step in terms of tools; a fix only
// a person can carry out is relayed to the user, quoted.
//
// Left out on purpose: anything admin (delete, import, settings), which is
// CLI only.
//
// # Concurrency
//
// The SDK may handle tool calls concurrently, but calls to ariesd go out
// one at a time on the session's connection. [Server.Serve] renews the
// session's claims on a goroutine of its own, while the session is at work
// ([Options.Heartbeat], docs/design/idle-claims.md), and the connection's reader
// goroutine hands pushed events to [Server.Push], which only counts them
// for the next tool result.
package mcpserver
