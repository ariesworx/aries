// Package conformance_test writes the harness SDK's golden fixtures from
// the Go protocol, key proof and DPoP implementations. Python and
// TypeScript SDKs run the same files unchanged.
package conformance_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ariesworx/aries/internal/dpop"
	"github.com/ariesworx/aries/internal/jose"
	"github.com/ariesworx/aries/internal/keyproof"
	"github.com/ariesworx/aries/internal/proto"
	"github.com/ariesworx/aries/internal/store"
)

var update = flag.Bool("update", false, "rewrite golden fixtures in testdata")

const (
	serverURL = "https://aries.example.com"
	projectID = "00000000-0000-4000-8000-000000000001"
	issueID   = "ar-a1b2c3d4"
	sessionID = "run-alice-1"
	machine   = "harness"
)

// SDKHarnesses are the hello and usage names the SDK sends. The server
// exports them once ar-ycqn6kic lands; until then an exported event
// names any of them other.
var SDKHarnesses = []string{"langchain", "langgraph", "crewai", "autogen", "adk", "sdk"}

func TestConformanceFixtures(t *testing.T) {
	t.Parallel()
	dir := "testdata"
	if *update {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range fixtures(t) {
		golden(t, dir, f.name, f.value)
	}
}

func TestFixturesHoldP384AndHarnessNames(t *testing.T) {
	t.Parallel()
	if *update {
		t.Skip("goldens are written by TestConformanceFixtures")
	}
	keyProof := readFixture(t, "key-proof.json")
	if !strings.Contains(keyProof, "ecdsa-sha2-nistp384") {
		t.Error("key-proof.json has no P-384 key-proof vector")
	}
	dpopFix := readFixture(t, "dpop.json")
	if !strings.Contains(dpopFix, `"ES384"`) || !strings.Contains(dpopFix, `"P-384"`) {
		t.Error("dpop.json has no ES384 P-384 proof inputs")
	}
	if strings.Contains(dpopFix, `"ES256"`) || strings.Contains(dpopFix, `"P-256"`) {
		t.Error("dpop.json still has ES256 inputs on the SDK path")
	}
	if !strings.Contains(dpopFix, "the server does not list ES384 for DPoP") {
		t.Error("dpop.json has no refusal when ES384 is not listed")
	}
	tlsFix := readFixture(t, "tls-policy.json")
	if !strings.Contains(tlsFix, "X25519MLKEM768") || !strings.Contains(tlsFix, "strict") {
		t.Error("tls-policy.json has no strict hybrid TLS policy")
	}
	hello := readFixture(t, "hello-welcome.json")
	harnesses := readFixture(t, "harnesses.json")
	for _, h := range SDKHarnesses {
		if !strings.Contains(hello, `"h":"`+h+`"`) && !strings.Contains(hello, `"h": "`+h+`"`) {
			t.Errorf("hello-welcome.json does not name harness %s", h)
		}
		if !strings.Contains(harnesses, `"`+h+`"`) {
			t.Errorf("harnesses.json does not name %s", h)
		}
	}
}

type fixture struct {
	name  string
	value any
}

func fixtures(t *testing.T) []fixture {
	t.Helper()
	return []fixture{
		{"hello-welcome.json", helloWelcome(t)},
		{"key-proof.json", keyProof(t)},
		{"dpop.json", dpopInputs(t)},
		{"tls-policy.json", tlsPolicy()},
		{"ops.json", ops(t)},
		{"errors.json", errorCodes()},
		{"idempotency.json", idempotency()},
		{"usage.json", usageFixtures(t)},
		{"harnesses.json", harnesses()},
	}
}

func golden(t *testing.T, dir, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join(dir, name)
	if *update {
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path) //nolint:gosec // a golden file named by the test
	if err != nil {
		t.Fatalf("%v (run go test -update to write it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s drifted from the code (run go test -update to rewrite it)", path)
	}
}

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name)) //nolint:gosec // a golden file named by the test
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func helloWelcome(t *testing.T) any {
	t.Helper()
	hellos := make([]map[string]any, 0, 2+len(SDKHarnesses))
	for _, p := range []int{14, 15} {
		hellos = append(hellos, map[string]any{
			"protocol": p,
			"frame": proto.Frame{
				T: proto.FrameHello, Version: "v0.12.0", Proto: p,
				Project: projectID, Session: sessionID, Machine: machine, Harness: "sdk",
			},
		})
	}
	for _, h := range SDKHarnesses {
		hellos = append(hellos, map[string]any{
			"protocol": 14,
			"harness":  h,
			"frame": proto.Frame{
				T: proto.FrameHello, Version: "v0.12.0", Proto: 14,
				Project: projectID, Session: sessionID, Machine: machine, Harness: h,
			},
		})
	}
	welcome := func(version string, lo, hi int) proto.Frame {
		return proto.Frame{
			T: proto.FrameWelcome, Version: version, Min: lo, Max: hi,
			Session: sessionID, Principal: "alice",
		}
	}
	refuse := func(p, lo, hi int, version string) proto.Frame {
		err := proto.CheckProto(p, lo, hi, version)
		if err == nil {
			t.Fatalf("CheckProto(%d, %d, %d) accepted", p, lo, hi)
		}
		return proto.Frame{T: proto.FrameWelcome, Version: version, Min: lo, Max: hi, Err: err}
	}
	return map[string]any{
		"baseline_protocol": 14,
		"note":              "The SDK speaks protocol 14. v0.12.0 accepts 13 to 14; main and the next release accept 14 to 15. A client outside the welcome's range is refused with code version and the connection closes. There is no step-down.",
		"hellos":            hellos,
		"welcomes": []map[string]any{
			{"server": "v0.12.0", "accepts": []int{13, 14}, "frame": welcome("v0.12.0", 13, 14)},
			{"server": "main", "accepts": []int{14, 15}, "frame": welcome("dev", 14, 15)},
		},
		"refusals": []map[string]any{
			{"client_protocol": 13, "server_min": 14, "server_max": 15, "frame": refuse(13, 14, 15, "dev")},
			{"client_protocol": 16, "server_min": 14, "server_max": 15, "frame": refuse(16, 14, 15, "dev")},
			{"client_protocol": 15, "server_min": 13, "server_max": 14, "frame": refuse(15, 13, 14, "v0.12.0")},
		},
	}
}

func keyProof(t *testing.T) any {
	t.Helper()
	priv := p384Key(t)
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	pub := signer.PublicKey()
	if pub.Type() != ssh.KeyAlgoECDSA384 {
		t.Fatalf("key type %s, want %s", pub.Type(), ssh.KeyAlgoECDSA384)
	}
	nonce := bytes.Repeat([]byte{0x11}, keyproof.NonceSize)
	exporter := bytes.Repeat([]byte{0x22}, keyproof.ExporterSize)
	offer := json.RawMessage(bytes.TrimSpace(keyproof.NewOffer(serverURL, []ssh.PublicKey{pub})))
	challengeBound := json.RawMessage(bytes.TrimSpace(keyproof.NewChallenge(0, nonce, keyproof.BindTLSExporter)))
	challengeNone := json.RawMessage(bytes.TrimSpace(keyproof.NewChallenge(0, nonce, keyproof.BindNone)))

	bound := transcriptOf(t, signer, nonce, exporter)
	unbound := transcriptOf(t, signer, nonce, nil)
	if err := verifyTranscript(t, signer, nonce, exporter, bound); err != nil {
		t.Fatal(err)
	}
	if err := verifyTranscript(t, signer, nonce, nil, unbound); err != nil {
		t.Fatal(err)
	}

	return map[string]any{
		"url":            serverURL,
		"connect_path":   keyproof.ConnectPath,
		"connect_url":    keyproof.ConnectURL(serverURL),
		"key_type":       ssh.KeyAlgoECDSA384,
		"public_key":     strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))),
		"nonce_hex":      hex.EncodeToString(nonce),
		"exporter_label": keyproof.ExporterLabel,
		"exporter_size":  keyproof.ExporterSize,
		"exporter_hex":   hex.EncodeToString(exporter),
		"offer":          offer,
		"challenges": map[string]any{
			"tls_exporter": challengeBound,
			"none":         challengeNone,
		},
		"transcripts": map[string]any{
			"v2_tls_exporter_hex": hex.EncodeToString(bound),
			"v2_none_hex":         hex.EncodeToString(unbound),
			"domain":              "aries-keyproof-v2",
			"note":                "Each part is an SSH string: a 32-bit big-endian length and the bytes. v2 is domain, URL, nonce, public key blob, exporter. The exporter is empty when bind is none. ECDSA signatures are randomized, so the fixture holds the transcript the key signs, not a signature.",
		},
		"proof_shape": map[string]any{
			"t": "key.proof",
			"v": 2,
		},
	}
}

func transcriptOf(t *testing.T, signer ssh.Signer, nonce, exporter []byte) []byte {
	t.Helper()
	rec := &recordSigner{Signer: signer}
	if _, err := keyproof.SignV2(rec, serverURL, nonce, exporter); err != nil {
		t.Fatal(err)
	}
	if len(rec.data) == 0 {
		t.Fatal("SignV2 signed no transcript")
	}
	return rec.data
}

func verifyTranscript(t *testing.T, signer ssh.Signer, nonce, exporter, transcript []byte) error {
	t.Helper()
	sig, err := signer.Sign(nil, transcript)
	if err != nil {
		return err
	}
	return keyproof.VerifyV2(signer.PublicKey(), serverURL, nonce, exporter, sig)
}

type recordSigner struct {
	ssh.Signer
	data []byte
}

func (s *recordSigner) Sign(r io.Reader, data []byte) (*ssh.Signature, error) {
	s.data = append([]byte(nil), data...)
	return s.Signer.Sign(r, data)
}

func p384Key(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	return parseP384(t, 0x42)
}

func p384DPoPKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()
	return parseP384(t, 0x43)
}

func parseP384(t *testing.T, fill byte) *ecdsa.PrivateKey {
	t.Helper()
	// Deterministic test key: not a secret, not a production key.
	raw := bytes.Repeat([]byte{fill}, 48)
	k, err := ecdsa.ParseRawPrivateKey(elliptic.P384(), raw)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func dpopInputs(t *testing.T) any {
	t.Helper()
	token := "example-access-token"
	sum := sha256.Sum256([]byte(token))
	ath := base64.RawURLEncoding.EncodeToString(sum[:])
	iat := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC).Unix()
	connect := serverURL + keyproof.ConnectPath
	tokenURL := serverURL + "/oauth/token"
	refuse := proto.Errf(proto.CodeAuth,
		"upgrade the server to a release that lists ES384 in /.well-known/aries dpop_algs",
		"the server does not list ES384 for DPoP")
	return map[string]any{
		"note":    "The SDK always signs DPoP with ES384 and a P-384 key. There is no ES256 fallback. The aries CLI's own behavior is unchanged. ECDSA signatures are randomized, so the fixture holds proof inputs, not a signed proof.",
		"sdk_alg": jose.AlgES384,
		"es384":   dpopAlgInputs(t, p384DPoPKey(t), jose.AlgES384, "P-384", token, ath, iat, connect, tokenURL),
		"refusal": map[string]any{
			"when":   "dpop_algs on /.well-known/aries, or dpop_signing_alg_values_supported, is absent or does not list ES384",
			"before": "credentials",
			"error":  refuse,
		},
		"workload_exchange": map[string]any{
			"method": "POST",
			"url":    tokenURL,
			"form": map[string]string{ //nolint:gosec // RFC 8693 URNs, not credentials
				"grant_type":         "urn:ietf:params:oauth:grant-type:token-exchange",
				"subject_token_type": "urn:ietf:params:oauth:token-type:jwt",
				"resource":           serverURL,
				"scope":              "ci",
				"machine":            machine,
			},
			"kinds": []string{"github-actions", "google", "azure"},
		},
	}
}

func tlsPolicy() any {
	return map[string]any{
		"strict_from": "2027-03-31",
		"default": map[string]any{
			"when":        "before 2027-03-31, unless the caller opts into strict mode",
			"offer":       []string{"X25519MLKEM768", "X25519"},
			"tls":         "1.3",
			"after":       "handshake, before credentials or requests",
			"hybrid":      "X25519MLKEM768",
			"unconfirmed": "warn and proceed",
			"other_group": "warn and proceed",
			"confirmed":   "proceed",
		},
		"strict": map[string]any{
			"when":                 "from 2027-03-31, or when a caller opts in earlier",
			"offer":                []string{"X25519MLKEM768"},
			"tls":                  "1.3",
			"success":              "hybrid by construction",
			"failure":              "refuse before credentials or requests",
			"node_empty_ephemeral": "does not matter: the only offered group is X25519MLKEM768",
		},
		"runtime_check": map[string]any{
			"python":       "pyOpenSSL get_group_name(); a missing or other name is unconfirmed",
			"node_24_19":   "getEphemeralKeyInfo().name; X25519MLKEM768 confirms the hybrid",
			"node_empty":   "getEphemeralKeyInfo() returns {}; in default mode that is unconfirmed",
			"node_too_old": "Node 22.0-22.19 and 24.0-24.4 do not negotiate X25519MLKEM768",
		},
	}
}

func dpopAlgInputs(t *testing.T, key *ecdsa.PrivateKey, alg, curve, token, ath string, iat int64, connect, tokenURL string) map[string]any {
	t.Helper()
	jwk, err := jose.PublicJWK(&key.PublicKey, "")
	if err != nil {
		t.Fatal(err)
	}
	thumb := dpop.Thumbprint(&key.PublicKey)
	if thumb != jwk.Thumbprint() {
		t.Fatalf("thumbprint %s, want JWK %s", thumb, jwk.Thumbprint())
	}
	return map[string]any{
		"alg":        alg,
		"typ":        "dpop+jwt",
		"curve":      curve,
		"jwk":        jwk,
		"thumbprint": thumb,
		"proofs": []map[string]any{
			{
				"name":   "websocket_upgrade",
				"htm":    "GET",
				"htu":    connect,
				"token":  token,
				"ath":    ath,
				"iat":    iat,
				"jti":    "example-jti-connect",
				"header": map[string]any{"typ": "dpop+jwt", "alg": alg, "jwk": jwk},
				"claims": map[string]any{"jti": "example-jti-connect", "htm": "GET", "htu": connect, "iat": iat, "ath": ath},
			},
			{
				"name":   "token_exchange",
				"htm":    "POST",
				"htu":    tokenURL,
				"token":  "",
				"ath":    "",
				"iat":    iat,
				"jti":    "example-jti-token",
				"header": map[string]any{"typ": "dpop+jwt", "alg": alg, "jwk": jwk},
				"claims": map[string]any{"jti": "example-jti-token", "htm": "POST", "htu": tokenURL, "iat": iat},
			},
		},
	}
}

func ops(t *testing.T) any {
	t.Helper()
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	in, out := int64(10), int64(4)
	issue := proto.Issue{
		ID: issueID, Title: "Example issue", Status: "open", Priority: 2, Type: "task",
		CreatedBy: "alice", CreatedAt: at, UpdatedAt: at, Rev: 1,
	}
	summary := proto.Summary{ID: issueID, Title: "Example issue", Status: "open", Priority: 2, Type: "task"}
	write := proto.WriteResult{ID: issueID, Rev: 2}
	req := func(id uint64, op string, args any, tp string) proto.Frame {
		f, err := proto.Request(id, op, args)
		if err != nil {
			t.Fatal(err)
		}
		f.Traceparent = tp
		return *f
	}
	res := func(id uint64, result any) proto.Frame {
		f, err := proto.Response(id, result, nil)
		if err != nil {
			t.Fatal(err)
		}
		return *f
	}
	tp := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	if _, ok := proto.ParseTraceContext(tp, ""); !ok {
		t.Fatal("example traceparent rejected")
	}
	return map[string]any{
		"note":        "One request and result per op the SDK exposes. prime is not a wire op: the SDK composes list, ready, inbox, subscribe, recall with prime, dates and workflow. No argument names a principal. Writes that take idem carry sdk- plus 32 hex digits.",
		"traceparent": tp,
		"prime_composition": []string{
			proto.OpList, proto.OpReady, proto.OpInbox, proto.OpSubscribe, proto.OpRecall, "dates", proto.OpWorkflow,
		},
		"ops": []map[string]any{
			{"op": proto.OpReady, "req": req(1, proto.OpReady, proto.LimitArgs{Limit: 5}, tp), "res": res(1, proto.ListResult{Issues: []proto.Summary{summary}})},
			{"op": proto.OpShow, "req": req(2, proto.OpShow, proto.ShowArgs{ID: issueID}, tp), "res": res(2, proto.ShowResult{Issue: issue})},
			{"op": proto.OpList, "req": req(3, proto.OpList, proto.ListArgs{Status: []string{"in_progress"}, Limit: 5}, ""), "res": res(3, proto.ListResult{Issues: []proto.Summary{summary}})},
			{"op": proto.OpStart, "req": req(4, proto.OpStart, proto.StartArgs{ID: issueID}, ""), "res": res(4, proto.StartResult{Issue: issue, Claim: &proto.Claim{Issue: issueID, By: "alice", Session: sessionID, Machine: machine, Epoch: 1, ClaimedAt: at, ExpiresAt: at.Add(15 * time.Minute)}})},
			{"op": proto.OpRenew, "req": req(5, proto.OpRenew, proto.RenewArgs{}, ""), "res": res(5, proto.ClaimsResult{Claims: []proto.Claim{{Issue: issueID, By: "alice", Session: sessionID, Machine: machine, Epoch: 1, ExpiresAt: at.Add(15 * time.Minute)}}})},
			{"op": proto.OpComment, "req": req(6, proto.OpComment, proto.CommentArgs{ID: issueID, Body: "Progress on the example.", Idem: "sdk-0123456789abcdef0123456789abcdef"}, ""), "res": res(6, proto.CommentResult{ID: "c-example"})},
			{"op": proto.OpHandoff, "req": req(7, proto.OpHandoff, proto.HandoffArgs{ID: issueID, Note: "Handing back.", Release: true, Idem: "sdk-1123456789abcdef0123456789abcdef"}, ""), "res": res(7, proto.HandoffResult{WriteResult: write})},
			{"op": proto.OpFinish, "req": req(8, proto.OpFinish, proto.FinishArgs{ID: issueID, Handoff: "Done.", Idem: "sdk-2123456789abcdef0123456789abcdef"}, ""), "res": res(8, proto.FinishResult{ID: issueID, Rev: 3})},
			{"op": proto.OpAccept, "req": req(9, proto.OpAccept, proto.AcceptArgs{ID: issueID, Tick: []int{1}, Idem: "sdk-3123456789abcdef0123456789abcdef"}, ""), "res": res(9, proto.AcceptResult{ID: issueID, Items: []proto.AcceptanceItem{{N: 1, Text: "Example item", State: "ticked"}}})},
			{"op": proto.OpRemember, "req": req(10, proto.OpRemember, proto.RememberArgs{Key: "example", Body: "A fact for the next session.", Idem: "sdk-4123456789abcdef0123456789abcdef"}, ""), "res": res(10, proto.WriteResult{ID: "example", Rev: 1})},
			{"op": proto.OpRecall, "req": req(11, proto.OpRecall, proto.RecallArgs{Prime: true, Limit: 10}, ""), "res": res(11, proto.RecallResult{Memories: []proto.Memory{{ID: "m1", Scope: "project", Key: "example", Body: "A fact for the next session.", Author: "alice", UpdatedBy: "alice", CreatedAt: at, UpdatedAt: at, Rev: 1}}})},
			{"op": proto.OpInbox, "req": req(12, proto.OpInbox, proto.InboxArgs{Limit: 20}, ""), "res": res(12, proto.InboxResult{Items: []proto.InboxItem{}, Unread: 0})},
			{"op": proto.OpSend, "req": req(13, proto.OpSend, proto.SendArgs{To: "run-bob-1", Text: "Ready for review."}, ""), "res": res(13, proto.SendResult{ID: 9, Recipients: 1})},
			{"op": proto.OpGates, "req": req(14, proto.OpGates, proto.GatesArgs{}, ""), "res": res(14, proto.GatesResult{Gates: []proto.Gate{}})},
			{"op": proto.OpUsage, "req": req(15, proto.OpUsage, proto.UsageArgs{Records: []proto.UsageRecord{{Harness: "sdk", RequestID: "req-1", Model: "example-model", At: at, Granularity: "request", Tokens: proto.Tokens{Input: &in, Output: &out}}}, Idem: "sdk-5123456789abcdef0123456789abcdef"}, ""), "res": res(15, proto.UsageResult{Added: 1})},
		},
	}
}

func errorCodes() any {
	codes := []proto.Code{
		proto.CodeNotFound, proto.CodeConflict, proto.CodeExists, proto.CodeCycle,
		proto.CodeInvalid, proto.CodeAcceptance, proto.CodeForbidden, proto.CodeUnavailable,
		proto.CodeVersion, proto.CodeAuth, proto.CodeBusy, proto.CodeStale,
	}
	out := make([]map[string]string, len(codes))
	for i, c := range codes {
		e := proto.Errf(c, "the next action", "the cause")
		out[i] = map[string]string{"c": string(e.Code), "m": e.Message, "fix": e.Fix}
	}
	return map[string]any{
		"note":  "A result error is {c, m, fix}. The SDK surfaces the code and the fix. Every refusal says what to do next.",
		"shape": proto.Error{Code: proto.CodeInvalid, Message: "the cause", Fix: "the next action"},
		"codes": out,
	}
}

func idempotency() any {
	example := "sdk-0123456789abcdef0123456789abcdef"
	return map[string]any{
		"prefix":  "sdk",
		"pattern": `^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`,
		"format":  "sdk- plus 32 lowercase hex digits (16 random bytes)",
		"example": example,
		"ops": []string{
			proto.OpComment, proto.OpHandoff, proto.OpFinish, proto.OpAccept,
			proto.OpRemember, proto.OpUsage,
		},
		"note": "One key per logical write. A retry of that write reuses the same key. The SDK does not queue writes: when the server is not reached, the call returns an error.",
	}
}

func usageFixtures(t *testing.T) any {
	t.Helper()
	at := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	in := int64(12)
	valid := make([]proto.UsageRecord, len(SDKHarnesses))
	for i, h := range SDKHarnesses {
		valid[i] = proto.UsageRecord{
			Harness: h, RequestID: "req-" + h, Model: "example-model",
			At: at, Granularity: "request", Tokens: proto.Tokens{Input: &in},
		}
	}
	now := at
	cases := []usageCase{
		{Name: "ok_sdk", Record: valid[len(valid)-1], OK: true},
		{Name: "bad_harness", Record: proto.UsageRecord{Harness: "SDK", RequestID: "req-1", Model: "example-model", At: at, Granularity: "request"}, Field: "harness"},
		{Name: "bad_request_id", Record: proto.UsageRecord{Harness: "sdk", RequestID: "-bad", Model: "example-model", At: at, Granularity: "request"}, Field: "request_id"},
		{Name: "bad_model", Record: proto.UsageRecord{Harness: "sdk", RequestID: "req-1", Model: "", At: at, Granularity: "request"}, Field: "model"},
		{Name: "bad_granularity", Record: proto.UsageRecord{Harness: "sdk", RequestID: "req-1", Model: "example-model", At: at, Granularity: "minute"}, Field: "granularity"},
		{Name: "request_with_span", Record: proto.UsageRecord{Harness: "sdk", RequestID: "req-1", Model: "example-model", At: at, Granularity: "request", SpanStart: &at}, Field: "span_start"},
	}
	for i := range cases {
		got := validateUsage(cases[i].Record, now)
		if cases[i].OK && got != "" {
			t.Errorf("%s: %s", cases[i].Name, got)
		}
		if !cases[i].OK && got == "" {
			t.Errorf("%s: accepted, want refusal of %s", cases[i].Name, cases[i].Field)
		}
		if !cases[i].OK && cases[i].Field != "" && !strings.Contains(got, cases[i].Field) {
			t.Errorf("%s: %q does not name %s", cases[i].Name, got, cases[i].Field)
		}
		cases[i].Error = got
	}
	return map[string]any{
		"request_id_pattern": proto.UsageRequestID.String(),
		"model_pattern":      proto.UsageModel.String(),
		"harness_pattern":    `^[a-z0-9-]{1,32}$`,
		"granularity":        []string{"request", "turn", "session"},
		"max_count":          store.MaxUsageCount,
		"max_span":           store.MaxUsageSpan.String(),
		"valid":              valid,
		"cases":              cases,
	}
}

type usageCase struct {
	Name   string            `json:"name"`
	Record proto.UsageRecord `json:"record"`
	OK     bool              `json:"ok"`
	Field  string            `json:"field,omitempty"`
	Error  string            `json:"error,omitempty"`
}

var harnessPattern = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func validateUsage(r proto.UsageRecord, now time.Time) string {
	epoch := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	switch {
	case !harnessPattern.MatchString(r.Harness):
		return "harness must be 1-32 lowercase letters, digits or hyphens"
	case !proto.UsageRequestID.MatchString(r.RequestID):
		return "request_id must be 1-255 ASCII letters, digits or _.:/+=@-, starting with a letter or digit"
	case !proto.UsageModel.MatchString(r.Model):
		return "model must be 1-128 ASCII letters, digits or _.:/+@-, starting with a letter or digit"
	case r.At.Before(epoch):
		return "at must be the request's time, after 2020"
	case r.At.After(now.Add(store.DefaultClientAhead)):
		return "at is more than the allowed clock skew past the server's clock"
	}
	switch r.Granularity {
	case "request":
		if r.SpanStart != nil {
			return "span_start is for turn and session records; a request has none"
		}
	case "turn", "session":
		if s := r.SpanStart; s != nil && (s.After(r.At) || s.Before(epoch)) {
			return "span_start must be after 2020 and no later than at"
		}
		if s := r.SpanStart; s != nil && r.At.Sub(*s) > store.MaxUsageSpan {
			return "span_start must be within 7 days of at; report a longer session in parts"
		}
	default:
		return "granularity must be request, turn or session"
	}
	for _, c := range []struct {
		name string
		v    *int64
	}{
		{"input", r.Input}, {"output", r.Output}, {"cache_write", r.CacheWrite},
		{"cache_write_1h", r.CacheWrite1h}, {"cache_read", r.CacheRead},
	} {
		if c.v != nil && (*c.v < 0 || *c.v > store.MaxUsageCount) {
			return fmt.Sprintf("%s must be from 0 to %d, or left out when unknown", c.name, int64(store.MaxUsageCount))
		}
	}
	if h := r.CacheWrite1h; h != nil && (r.CacheWrite == nil || *h > *r.CacheWrite) {
		return "cache_write_1h is part of cache_write, so needs it and cannot exceed it"
	}
	return ""
}

func harnesses() any {
	return map[string]any{
		"hello_and_usage": SDKHarnesses,
		"in_house":        "sdk",
		"export_note":     "ariesd exports these names once ar-ycqn6kic lands. Until then an exported event reports other. This change does not edit internal/server/export.go.",
	}
}
