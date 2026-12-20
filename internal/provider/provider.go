// Package provider is Jenab's side of the LLM APIs (SPEC 3.8). Each backend
// (provider/anthropic, provider/openai, provider/gemini, provider/ollama,
// provider/fake)
// implements Provider and handles its own protocol only. The Registry adds
// the rules every provider shares: the limits, the pause per provider, the
// stall timeouts, the truncation check and secret redaction.
package provider

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"time"

	"github.com/amir-saatchi/jenab/internal/chat"
)

// Provider is one connected API.
//
// Stream sends one request and yields its events: deltas while text and
// thinking arrive, each part once it is finished (in message order), and
// EventDone last. A stream that ends without the API's end marker ends with
// a Transport error instead (SPEC 3.8). A tool call whose arguments are not
// valid JSON is still a call, made by ToolCall. Stream never retries; it
// yields at most one error, and nothing after it.
type Provider interface {
	Stream(ctx context.Context, req Request) iter.Seq2[Event, error]
	// Models lists the models the key can use.
	Models(ctx context.Context) ([]ModelInfo, error)
}

// Request is one model request.
type Request struct {
	Model    string // the provider's model ID; the Registry resolves aliases and "provider/model"
	System   []Block
	Messages []chat.Message
	Tools    []ToolDef
	// ToolChoice ToolsNone asks for an answer without tool calls while
	// the tools stay in the request, so its cached prefix holds (SPEC
	// 8.3). APIs without a tool choice get no tools. Empty lets the
	// model choose.
	ToolChoice string
	// Schema is the JSON Schema of the answer, an object, for an answer in
	// JSON (SPIKE-030). The prompt carries it too, the same for every
	// model; a backend passes it to the API's JSON mode where the API has
	// one, and ignores it otherwise. A request with both a schema and
	// tools sends both. When the API rejects the schema, the Registry
	// sends the request again without it, and drops it from then on for
	// the same model, use of tools and schema (SPEC 3.8). Empty means
	// none.
	Schema    json.RawMessage
	MaxTokens int
	// Thinking asks for the model's thinking where it has it. False turns
	// it off where the API allows (Ollama: think false).
	Thinking bool
	// Known is the model's catalog entry, set by the Registry; nil for a
	// model the catalog doesn't know. Backends read protocol facts from it.
	Known *Model
	// Context is the model's context window in tokens, set by the Registry
	// from the catalog or the settings. Ollama sends it as num_ctx.
	Context int
	// Image reads an image part's bytes from the bucket. Images in the
	// messages need it.
	Image func(ctx context.Context, ref string) ([]byte, error)
	// OnSend, when set, is called by the Registry once the call has its
	// slots and its provider's pause is over, just before the request is
	// sent: the time before it is waiting, not the model's work (SPEC
	// 6.5, 7.6). It isn't called when the call ends before that.
	OnSend func()
}

// ToolsNone is the ToolChoice for an answer without tool calls.
const ToolsNone = "none"

// Block is a piece of the system prompt. Cache marks a cache point after it
// (SPEC 3.1); APIs without explicit cache points ignore it.
type Block struct {
	Text  string
	Cache bool
	Name  string // what the block is, for the turn inspector (SPEC 8.4); not sent
}

// ToolDef is a tool as the model sees it.
type ToolDef struct {
	Name        string
	Description string
	Schema      json.RawMessage // JSON Schema of the arguments, an object
}

// EventKind says what an Event carries.
type EventKind string

const (
	// EventDelta: Text is new text of the part being written; PartKind is
	// text or thinking. For the screen only; the parts are what is stored.
	EventDelta EventKind = "delta"
	// EventPart: Part is a finished part: text, thinking (with its
	// signature) or a tool call (with its extras).
	EventPart EventKind = "part"
	// EventDone: Usage and Stop. Always the last event of a complete stream.
	EventDone EventKind = "done"
	// EventWait: the provider is paused after a rate limit or an
	// overload (Paused says which); Wait is how long until the request is
	// sent. Wait 0 means the wait is over and the request is sent now.
	// Only the Registry sends it.
	EventWait EventKind = "wait"
	// EventAlive: the provider sent data the backend keeps until a part is
	// finished, such as tool-call arguments. It carries nothing; it tells
	// the Registry's stall watchdog the stream is moving. Backends send it
	// through a Heartbeat.
	EventAlive EventKind = "alive"
)

// Event is one streamed event.
type Event struct {
	Kind     EventKind
	PartKind chat.PartKind
	Text     string
	Part     *chat.Part
	Usage    *chat.Usage
	Stop     StopReason
	Wait     time.Duration
	Paused   ErrorKind // EventWait: why the provider is paused
}

// StopReason is why the model stopped.
type StopReason string

const (
	StopEnd       StopReason = "end"        // the answer is complete
	StopToolUse   StopReason = "tool_use"   // it wants its tool calls run
	StopMaxTokens StopReason = "max_tokens" // cut at MaxTokens
	StopRefused   StopReason = "refused"    // a content filter or refusal
)

// ToolCall makes a call from the arguments a model sent. No arguments are
// an empty object. Arguments that are not a JSON object (invalid JSON, or
// null, an array, a string) go in Invalid, with Args {}: the agent tells
// the model, or drops the call if the answer was cut at MaxTokens (SPEC
// 3.8).
func ToolCall(id, name, args, extra string) *chat.ToolCall {
	c := &chat.ToolCall{ID: id, Name: name, Args: json.RawMessage(`{}`), Extra: extra}
	switch {
	case strings.TrimSpace(args) == "":
	case isObject([]byte(args)):
		c.Args = json.RawMessage(args)
	default:
		c.Invalid = args
	}
	return c
}

// ModelInfo is a model the provider lists, with what it reports about it.
// Zero means not reported.
type ModelInfo struct {
	ID      string
	Name    string
	Context int
	Output  int
}
