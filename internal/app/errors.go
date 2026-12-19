package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"

	"github.com/amir-saatchi/jenab/internal/agent"
	"github.com/amir-saatchi/jenab/internal/appinfo"
	"github.com/amir-saatchi/jenab/internal/bucket"
	"github.com/amir-saatchi/jenab/internal/chatexport"
	"github.com/amir-saatchi/jenab/internal/project"
	"github.com/amir-saatchi/jenab/internal/provider"
	"github.com/amir-saatchi/jenab/internal/store"
)

// UIError is what the UI gets for a failed call (Q25): a kind it can
// act on, a short plain-English message, and the details for *Copy
// details*.
type UIError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Details string `json:"details,omitempty"`
	// Cause is the known error it was made from, such as agent.ErrInTurn,
	// so a caller in this process can tell apart errors of one kind with
	// errors.Is. Only the sentinel is kept, never the error's own text.
	Cause error `json:"-"`
}

// The kinds of UIError.
const (
	KindInvalid  = "invalid"   // the input can be fixed: a bad title, an empty message
	KindNotFound = "not_found" // the project, chat or object is gone
	KindBusy     = "busy"      // not now: the chat is in a turn, nothing waits
	KindReadOnly = "read_only" // the project is open read-only after damage (2.7)
	KindClosing  = "closing"   // the app is shutting down
	KindProvider = "provider"  // a model provider failed (3.8)
	KindInternal = "internal"  // a bug or a system failure; it is logged
)

func (e *UIError) Error() string { return e.Message }

// Unwrap is Cause, nil for an error not made from a known one.
func (e *UIError) Unwrap() error { return e.Cause }

// known are the errors with their own message, checked in order.
var known = []struct {
	err  error
	kind string
	msg  string
}{
	{agent.ErrRefused, KindClosing, appinfo.Name + " is shutting down."},
	{project.ErrClosed, KindClosing, appinfo.Name + " is shutting down."},
	{agent.ErrEmpty, KindInvalid, "The message is empty."},
	{agent.ErrQuote, KindInvalid, "The quote is not from a message of this chat."},
	{agent.ErrInTurn, KindBusy, "The chat is in a turn. Wait for it to end, or stop it."},
	{agent.ErrNoRetry, KindBusy, "There is nothing to retry."},
	{agent.ErrRefreshing, KindBusy, "Memory is being refreshed. Wait for it to end, or stop it."},
	{agent.ErrNothingToRefresh, KindBusy, "There are no new turns to review."},
	{agent.ErrNotWaiting, KindBusy, "The chat no longer waits for this answer."},
	{agent.ErrBadAnswer, KindInvalid, "The answer doesn't fit the card."},
	{project.ErrNoName, KindInvalid, "A project needs a name."},
	{project.ErrExportRunning, KindBusy, "An export of this project is running already. Open Export… again to follow it or stop it."},
	{project.ErrExportExists, KindInvalid, "Something is already there. Choose another name, or an empty folder."},
	{project.ErrExportInside, KindInvalid, "An export can't go inside the project's own folder."},
	{project.ErrNoSpace, KindInvalid, "There isn't enough free disk space there for the export."},
	{chatexport.ErrFormat, KindInvalid, "Choose Markdown or JSON."},
	{chatexport.ErrWrite, KindInvalid, "The file can't be written there. Choose another place."},
	{store.ErrMother, KindInvalid, "The " + appinfo.Mother + " chat can't be archived or deleted, or get a role."},
	{store.ErrTitleTaken, KindInvalid, "Another chat has this title."},
	{store.ErrBadTitle, KindInvalid, "A title needs 1 to 100 characters on one line."},
	{store.ErrTooLong, KindInvalid, "The text is too long."},
	{store.ErrReadOnly, KindReadOnly, "The project is open read-only after damage."},
	{store.ErrUndoWindow, KindInvalid, "This turn is past the undo window. Its changes are kept as history only."},
	{store.ErrNothingToUndo, KindBusy, "There is nothing to undo."},
	{store.ErrNothingToRewind, KindBusy, "There are no later turns to take out."},
	{store.ErrRewindGone, KindBusy, "The rewind is undone already, or past the undo window."},
	{store.ErrRewindMoved, KindBusy, "The chat went on after the rewind, so its turns can't come back."},
	{store.ErrNewerFormat, KindInvalid, "The project was saved by a newer version of " + appinfo.Name + "."},
	{bucket.ErrBadKey, KindInvalid, "That isn't a usable file name."},
	{store.ErrNotFound, KindNotFound, "It no longer exists."},
	{bucket.ErrNotFound, KindNotFound, "It no longer exists."},
	{provider.ErrUnknownModel, KindInvalid, "That model isn't connected."},
	{provider.ErrUnknownProvider, KindNotFound, "That provider isn't connected."},
	{provider.ErrBadName, KindInvalid, "A provider name can't be empty or hold /, : or spaces."},
	{provider.ErrBadBaseURL, KindInvalid, "That base URL can't be used. It needs https (http only for this computer), and no user name, query or fragment."},
	{provider.ErrBadField, KindInvalid, "Fill in the base URL's fields with letters, digits, - or _."},
	{provider.ErrNeedKey, KindInvalid, "An API key is needed."},
	{provider.ErrKeyTooLong, KindInvalid, "That API key is too long."},
}

// toUI turns err into a *UIError. Known kinds get their message; anything
// else is "Something went wrong" and is logged (Q24: errors are logged
// once, here). redact removes secrets from the details (6.7).
func toUI(err error, log *slog.Logger, redact func(string) string, what string) error {
	var ue *UIError
	if errors.As(err, &ue) {
		return ue
	}
	details := redact(err.Error())
	if m := partMessage(err); m != "" {
		return &UIError{Kind: KindInternal, Message: m, Details: details}
	}
	for _, k := range known {
		if errors.Is(err, k.err) {
			return &UIError{Kind: k.kind, Message: k.msg, Details: details, Cause: k.err}
		}
	}
	var pe *provider.Error
	if errors.As(err, &pe) {
		return &UIError{Kind: KindProvider, Message: redact(pe.Error()), Details: details}
	}
	var big *store.UndoTooBigError
	if errors.As(err, &big) {
		return &UIError{Kind: KindInvalid, Message: fmt.Sprintf("This turn changed %d rows. Undo can revert at most %d at once.", big.Rows, big.Max), Details: details}
	}
	var mc *store.MemoryCapError
	if errors.As(err, &mc) {
		return &UIError{Kind: KindInvalid, Message: fmt.Sprintf("Not saved: %s memory would be about %d tokens, over its cap of %d. Make it shorter.", mc.Scope, mc.Tokens, mc.Cap), Details: details}
	}
	var le *levelError
	if errors.As(err, &le) {
		return &UIError{Kind: KindInvalid, Message: le.Error(), Details: details}
	}
	if we, ok := errors.AsType[*project.WorkspaceError](err); ok {
		return &UIError{Kind: KindInvalid, Message: we.Msg, Details: details}
	}
	if be, ok := errors.AsType[*project.BlockedError](err); ok {
		return &UIError{Kind: KindInvalid, Message: "Not saved: " + be.Error() + ". Use .gitignore patterns, such as .env* or secrets/.", Details: details}
	}
	var he *project.HostError
	if errors.As(err, &he) {
		return &UIError{Kind: KindInvalid, Message: fmt.Sprintf("%q isn't a host. Give a name or an address alone, such as nas.local or 127.0.0.1, without http://, a path or a port.", strings.TrimSpace(he.Host)), Details: details}
	}
	// A call cancelled by its caller or by quitting is no failure to log.
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &UIError{Kind: KindClosing, Message: "The call was cancelled.", Details: details}
	}
	log.Error("app: call failed", "call", what, "err", details)
	return &UIError{Kind: KindInternal, Message: "Something went wrong.", Details: details}
}

// levelError is a bad approval level from the UI.
type levelError struct{ level string }

func (e *levelError) Error() string {
	return fmt.Sprintf("%q is not an approval level; use strict, standard or auto", e.level)
}

// guard ends every service method (Q26): it recovers a panic, logs it with
// its stack, and turns *err into a *UIError.
func (b *base) guard(what string, err *error) {
	if r := recover(); r != nil {
		v := b.redact(fmt.Sprint(r))
		b.log.Error("app: panic", "call", what, "panic", v, "stack", string(debug.Stack()))
		*err = &UIError{Kind: KindInternal, Message: "Something went wrong.", Details: v}
		return
	}
	if *err != nil {
		*err = toUI(*err, b.log, b.redact, what)
	}
}

// partMessage says which parts of a turn outside project.db failed after
// the rest of its undo or redo was in (agent.PartError), both if both
// did; "" if none.
func partMessage(err error) string {
	var pe *agent.PartError
	if !errors.As(err, &pe) {
		return ""
	}
	var parts []string
	if errors.Is(err, agent.ErrRolesNotUndone) {
		parts = append(parts, "its chat roles")
	}
	if errors.Is(err, agent.ErrUserMemoryNotUndone) {
		parts = append(parts, "its edits of user memory")
	}
	verb, again := "undone", "Undo"
	if pe.Redo {
		verb, again = "redone", "Redo"
	}
	return fmt.Sprintf("The turn was %s, but %s weren't. %s it again to finish.", verb, strings.Join(parts, " and "), again)
}
