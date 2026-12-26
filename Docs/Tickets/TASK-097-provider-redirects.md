# TASK-097 — A provider's redirect must not leave its host
**Type:** Task
**Status:** Done
**Gate:** 4
**Needs:** P1-08, TASK-004

## Goal
A code review on 2026-12-25 found that a redirect from a provider is followed without the host guard (3.8). `Guard.Do` (`internal/provider/connection.go`) checks the scheme and host once, then calls `next`, which is the whole HTTP client. No backend sets `CheckRedirect`:
- Gemini (`internal/provider/gemini/gemini.go`) and Ollama (`internal/provider/ollama/ollama.go`) build a plain `&http.Client{}`.
- Anthropic (`internal/provider/anthropic/anthropic.go`) and OpenAI (`internal/provider/openai/chat.go`) pass the guard as SDK middleware and use the SDK's client, `http.DefaultClient`, unless one is given.

So a 307 or 308 can lead to another host, or from https to http, and the guard never sees that hop. The comment on `Guard` promises that "a request goes only to the connection's own scheme and host". The one on `CheckBaseURL` says "a key never travels in clear text over a network".

What can leave, from reading Go's `net/http` (not run): `x-api-key` and `x-goog-api-key` are kept on every redirect. `Authorization` is dropped only for another domain, not for a subdomain, another port or another scheme. The body is sent again on 307 and 308. So a key and the chat can reach a host the connection was never meant to talk to, or travel in clear text.

## Scope
1. **One place builds the HTTP client** for every backend, with a `CheckRedirect`. It also keeps this rule on a client that is passed in (`Connection.HTTP`).
2. **The rule:** refuse a hop that leaves the guard's scheme and host, or refuse every redirect if no provider needs one. The ticket decides and records which.
3. **The error** is clear, names the two hosts and holds no key. It is not tried again: today a failure without an HTTP error status becomes a transport error, which is retried.
4. **The same rule for every backend and every model.** The provider layer alone handles this, with no case per model and no guessing from the base URL.
5. **Every request:** list what each backend sends (chat, model list, the check on *Connect*, Ollama's `/api/show`) and cover each one that uses this client.

## Done when
- One test per backend (Anthropic, OpenAI chat, OpenAI responses, Gemini, Ollama): a local test server redirects to a second local server, and the second gets no request.
- A test for a redirect from https to http on the same host.
- A test that the redirect error's text holds no key, and that the request is not retried.
- Tests for the model list and the *Connect* check.

## Result
Merged on 2026-12-27. Report: [TASK-097-report.md](reports/TASK-097-report.md).

- **The rule:** a redirect is followed only to the connection's own scheme, host and port, as the same request. A self-hosted server may redirect within itself; the key goes nowhere new.
- Anthropic, Gemini and Ollama leaked the key, and on 307 and 308 the chat. The OpenAI backends did not, as openai-go checks every hop itself; their refusal was retried, though, and its text held the whole address.
- `NewGuard` builds the one HTTP client of every backend. All of them now wait at most 10 minutes for an answer's headers, as the two SDKs did before.

### Open
- *Connect* and the model list could have a shorter limit than 10 minutes, and one for the whole answer: a list whose body never ends still hangs.
- A refused redirect of Ollama's `/api/show` shows no error; the thinking setting is left out, as for any other failure of that request.
