# TASK-097: a provider's redirect must not leave its host

## What was broken
Seen with two local servers, before the fix:

| Backend | Redirect to another port on the same IP, 301/302/303 | The same, 307/308 | https to http, same host, 307 |
|---|---|---|---|
| Anthropic | key sent | key and chat sent | key and chat in clear text |
| Gemini | key sent | key and chat sent | key and chat in clear text |
| Ollama | key sent | key and chat sent | key and chat in clear text |
| OpenAI, both APIs | nothing sent | nothing sent | nothing sent |

- **One claim of the ticket is wrong.** The OpenAI backends did not leak. openai-go v3.66.0 checks the origin of every hop itself, also on an `http.Client` that is passed in. What was wrong there: the refusal came back as `transport`, so it was retried, and its text held the whole `Location` with its query.
- To an unrelated domain Go drops `Authorization`, so there Ollama's key would stay but the chat would still go (read in Go's code, not run). Anthropic's and Gemini's own headers go everywhere.
- The other claims hold. The model list, *Connect* and Ollama's `/api/show` leaked the key the same way.
- Also found: on 301, 302 and 303 every backend sent the chat request on as a GET without its body and took the answer as the model's.
- **A second correction to the ticket:** without a passed-in client, the Anthropic and OpenAI SDKs don't use `http.DefaultClient`. Each makes its own client: a clone of `http.DefaultTransport` that waits at most 10 minutes for an answer's headers. Gemini and Ollama had no such limit.

## What changed
- `internal/provider/connection.go`: `NewGuard` builds the one HTTP client, `Guard.HTTP`: a copy of `Connection.HTTP`, or one with the backends' shared transport. Its `CheckRedirect` holds the rule. A check the passed-in client already had is asked too, after ours.
- The backends send with `Guard.HTTP` and build no client of their own.
- `Guard.Fail` makes a refused redirect an error of kind `request`, which no caller retries.
- **Shared transport:** one clone of `http.DefaultTransport` for all backends, so connections are used again, with a 10-minute limit for the answer's headers. My first commit had lost that limit for Anthropic and OpenAI: a server that took the model list's request and never answered would have held *Connect* for ever. Gemini and Ollama now have it too. A default that isn't an `*http.Transport` is used as it is.
- The limit is the registry's first-event limit for Ollama, which starts before the request is sent. So a slow local model still ends with the registry's stall error, not earlier.
- **Transport errors** name only scheme, host and port of the address, also when no redirect was involved. The cause and `errors.Is`/`As` are kept.
- `Guard.Do` compares the first hop the same way as a redirect.

## The rule
**A redirect is followed only to the connection's own scheme, host and port, as the same request, at most 10 times.**

Why not refuse all: a self-hosted server or a gateway may move a path within itself, and that takes the key nowhere new. Why not more: the user gave the key to one address. Each hop is compared with the connection, not with the hop before.

| Case | Result |
|---|---|
| Other host, subdomain, other port, https to http, http to https | refused |
| Leaves and comes back | refused at the first hop |
| Upper case A to Z, `:443` written out | same host, followed |
| Letters that only Unicode folds, such as `ſ` for `s` | refused |
| Dot at the end of the name | refused: browsers and the OpenAI SDK see another origin, so all backends agree |
| `localhost` against `127.0.0.1` | refused: they can be different servers |
| User name in the `Location` | refused, not shown |
| 301, 302, 303 on a POST | refused: the GET would lack the content. On a GET they are followed |
| 307, 308 on the same host | followed with body and key |
| More than 10 in a row | refused |
| `Location` that can't be read | not followed by `net/http`; same error kind, names only the connection's host |

The `Referer` that `net/http` adds is taken off, as it is not an allowed header.

The error reads: "https://a.test redirects to https://b.test, so the request was not sent on. This can also be a login page of your network. Connect again with another base URL only if the provider itself says that it has moved".

The target comes from the server, so the text shows it with care: scheme, host and port only, known secrets redacted, visible ASCII only (punycode, else `%XX`), and a long host cut at its start, since its end says whose it is. The text stays within the 300 characters a turn shows.

## Requests and tests
In `internal/provider/backends/redirect_test.go`; the redirect tests run over every request below.

| Backend | Chat | Model list (also *Connect*) | Other |
|---|---|---|---|
| Anthropic | `POST /v1/messages` | `GET /v1/models` | |
| OpenAI | `POST /v1/responses` | `GET /v1/models` | |
| OpenAI-compatible | `POST /v1/chat/completions` | `GET /v1/models` | |
| Gemini | `POST /v1beta/interactions` | `GET /v1beta/models` | |
| Ollama | `POST /api/chat` | `GET /api/tags` | `POST /api/show` |

There are no token-counting or embedding requests. `fake` sends nothing.

- `TestRedirectToAnotherHost`: five statuses; the second server gets nothing, the first gets one request.
- `TestRedirectRule`: the spellings above and https to http, with a passed-in client.
- `TestRedirectDropsBody`, `TestRedirectLoop`.
- `TestRedirectOnConnect`: `Registry.Connect` stores no key; `Registry.Models` and `Registry.Stream` give the same error and don't pause the provider. `/api/show` leaks nothing there, and *Connect* goes on without its answer.
- `TestRedirectLeavesClientAlone`: the passed-in client is unchanged.
- `TestTransportErrorText`: no connection at once, or after a redirect on the same host. Not for `/api/show`, whose error the backend drops.
- `TestSilentServer`, `TestSlowLocalModel`: the 10-minute limit for each backend's model list, and the registry's limit first for Ollama's chat. They run on `synctest`'s clock.
- `internal/provider/guard_test.go`: the shared transport, the case of host names, the length of the text.

## Checked and found fine
- Web search and pages (`internal/web`, read only): a redirect to another origin loses the key's header, and a POST body is not sent on.
- The check whether Ollama runs (`internal/app/connect.go`) follows redirects, but sends no key and no chat.
- The bench and probe tools send a local token to 127.0.0.1, to our own app. Left as they are.
- The scenario runner uses the same backends. `spikes/` was not looked at closely and not changed.

## Open
- When `/api/show` fails, the Ollama backend goes on without its answer, as before. A refused redirect there shows no error; the thinking setting is then left out.
- The unreadable `Location` is found by the text of `net/http`'s error, as Go has no error value for it. If Go changes the text, a test fails; the call would then be retried as before, still without following.
- The limit is for the headers only. A model list whose headers come but whose body never ends still hangs, as before.
- A turn puts "refused the request" before the text and "Check the provider's settings" after it. It reads well enough, so the agent is unchanged.
- A provider can't be given a new base URL under its name; the user removes it first, or picks another name.
- That turns, subagents, *Refresh memory* and `llm` steps don't retry follows from `Retryable()`, which they all use. No test runs a redirect through them.

## Suggested SPEC text
In 3.8, under *Errors and retries*:

> - **Redirects** (TASK-097): a redirect is followed only to the connection's own scheme, host and port, at most 10 in a row, and only as the same request: a 301, 302 or 303 that would turn a POST into a GET is refused. The case of A to Z and a written-out default port don't matter. Any other redirect is refused before anything is sent there, for every kind and every request, so a key and a chat never reach another host or travel in clear text. The error is of kind `request`, names both addresses without path or query, and is not retried. It never suggests the target as the new base URL, since it may be a login page of the network or an attacker's.
> - **A silent server:** every backend waits at most 10 minutes for the headers of an answer. This also ends a model list or a *Connect* that gets none.

In the table of kinds, `request`: add "a refused redirect" to the examples.
