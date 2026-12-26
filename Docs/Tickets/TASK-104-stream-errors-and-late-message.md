# TASK-104 — A provider's error must stop the turn with its reason, and every message must get an answer
**Type:** Task
**Status:** Open
**Gate:** 4
**Needs:** P1-08, P1-10

## Goal
A code review on 2026-12-25 found two faults in the provider layer (3.8) and the turn loop (8.3). An error inside a stream can be retried as a lost connection, and a message sent as a turn ends can stay unanswered. Both were found by reading the code; none was run or reproduced. TASK-097 is the related provider ticket, and its scope is not repeated here.

## Scope
1. **An error inside a stream keeps its meaning.** A provider answers 200, starts streaming, then sends an `error` object: the credit is used up, or the request is invalid. The turn sends the same request again for up to 10 minutes, perhaps paying for the input each time, then says the provider is "not reachable". In the Chat Completions backend (`internal/provider/openai/chat.go`), `Guard.Fail` (`internal/provider/connection.go`) sees status 200 and returns a `Transport` error, which is retried. The Ollama backend (`internal/provider/ollama/ollama.go`) does the same with the `error` text of a stream line.
2. **Check first.** The path is traced, but it was not checked which connected providers send errors inside a stream, or in what shape. The first step is to check that and to record it, with recorded or written stream samples for the tests.
3. **The fix for stream errors.** The error's code and message are read and classified with `Classify` (`internal/provider/error.go`), as the OpenAI Responses, Anthropic and Gemini backends already do. A used-up quota and a bad request then stop the turn at once with the provider's reason. A rate limit and a server error are still retried. `Classify` looks for quota and overflow texts only with a 4xx status, so an error with such a text and no usable code must still be recognised. `Transport` stays for an error with no usable code and no known text.
4. **A message sent as a turn ends is answered.** The model finishes, and the user presses *Send* just before the chat goes idle. The message is stored and shown, but nothing answers it, and there is no error and no *Retry*. In `runner.turn` (`internal/agent/turn.go`), the `newMessages` check and `idle` take the chat's lock separately, with `answered` between them, which can write to `chats.db`. `Orchestrator.Send` (`internal/agent/agent.go`) still sees a running turn in that gap, so it queues nothing. Every message sent without *Stop* must be answered, by this turn or by a new one: the last check and going idle must be one step under the lock.

## Rules
- The fix is the same for every provider and every model. The provider layer alone handles protocol quirks, and nothing guesses the provider from the base URL.
- An error's text never holds a key.
- Tests use local test servers or the fake provider, never a real one.

## Done when
- For Chat Completions and for Ollama, a stream that sends a quota error: the turn stops after one request, with the "quota or credit is used up" notice.
- For both, a stream that sends an invalid-request error: one request, and the notice holds the provider's text.
- For both, a stream that sends a rate limit or a server error: the request is retried as today.
- For both, an in-stream error with no code and no known text: it is still a transport error.
- A test that the error's text holds no key.
- A test that calls `Send` between the turn's last check and `idle`, through a test hook: the message gets an answer.
- A test that *Stop* at the same point still ends the turn.
