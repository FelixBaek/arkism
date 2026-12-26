package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"regexp"
	"slices"
	"strings"
	"syscall"

	"github.com/FelixBaek/arkism/internal/memory"
)

// startupError says what memoryd was reading or opening when it stopped, and which settings decide it.
type startupError struct {
	step     string
	settings []string
	err      error
}

func (e startupError) Error() string { return e.step + ": " + e.err.Error() }
func (e startupError) Unwrap() error { return e.err }

// during names the step an error stopped; a nil error stays nil.
func during(step string, err error, settings ...string) error {
	if err == nil {
		return nil
	}
	return startupError{step, settings, err}
}

// daemonFailureMessage keeps raw errors, which may carry connection strings, out of the log. It prints only
// fixed text: a daemonUsageError, the restore states in restoreFailureMessages, a memory.StoreProblem, or the
// failed step, a known class of cause and the names (never the values) of the settings to check.
func daemonFailureMessage(err error) string {
	var usage daemonUsageError
	if errors.As(err, &usage) {
		return "memoryd stopped: invalid option: " + usage.Error()
	}
	for _, known := range restoreFailureMessages {
		if errors.Is(err, known.err) {
			return "memoryd stopped: " + known.message
		}
	}
	var problem *memory.StoreProblem
	if errors.As(err, &problem) {
		return "memoryd stopped: " + problem.Problem
	}
	names := settingNames(err)
	at := startupError{step: "configuration or dependency failure"}
	for inner := err; errors.As(inner, &at); { // the innermost step says most
		inner = at.err
	}
	if len(names) == 0 {
		names = at.settings
	}
	message := "memoryd stopped: " + at.step
	if reason := failureReason(err); reason != "" {
		message += ": " + reason
	}
	if len(names) > 0 {
		message += "; check " + strings.Join(names, ", ")
	}
	return message + " (raw errors suppressed)"
}

var settingName = regexp.MustCompile(`\b(?:ARKISM|MEMORY|SKILL_LLM|TEI|OLLAMA|GEMINI|JEV)(?:_[A-Z0-9]+)+\b`)

// settingNames are the memoryd variables an error's text mentions.
func settingNames(err error) []string {
	var out []string
	for _, name := range settingName.FindAllString(err.Error(), -1) {
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// failureReason is the class of a cause, in fixed words.
func failureReason(err error) string {
	for _, known := range []struct {
		err    error
		reason string
	}{
		{syscall.EADDRINUSE, "the address is already in use"},
		{syscall.EADDRNOTAVAIL, "the address does not belong to this computer"},
		{fs.ErrPermission, "permission denied"},
		{fs.ErrNotExist, "the file or directory does not exist"},
		{context.DeadlineExceeded, "no answer within the time limit"},
		{memory.ErrDenied, "the token is missing, wrong, replaced or expired (it lasts at most 90 days), or has no permission for this"},
		{memory.ErrInvalid, "a value is missing or not allowed"},
		{memory.ErrUnavailable, "something it depends on did not answer as expected"},
	} {
		if errors.Is(err, known.err) {
			return known.reason
		}
	}
	if memory.ConnectionRefused(err) {
		return "nothing accepts connections there"
	}
	var address *net.AddrError
	if errors.As(err, &address) {
		return "it is not an address such as 127.0.0.1:8091"
	}
	// Windows reports a taken port with a number that is not syscall.EADDRINUSE; the failed call says enough.
	var listen *net.OpError
	if errors.As(err, &listen) && listen.Op == "listen" {
		if errors.Is(err, syscall.Errno(10013)) { // Hyper-V, WSL and Docker reserve ranges of ports
			return "Windows does not allow this port: it is reserved, or another program holds it"
		}
		return "it is in use by another program or is not an address of this computer"
	}
	return ""
}
