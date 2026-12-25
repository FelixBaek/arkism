package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

// tokenRenewal is one look at a token file: a token that ends within that time is replaced, or with now any
// token at once, whatever the file holds.
type tokenRenewal struct {
	principal, file string
	within, ttl     time.Duration
	now             bool
}

// run puts the next token into FILE.next before the database takes it, so when a run is interrupted between
// the two, the next one finishes it. The caller sees to it that two runs do not overlap.
func (r tokenRenewal) run(ctx context.Context, p *memory.Postgres) error {
	pending := r.file + ".next"
	if next, err := readTokenFile(pending); err == nil {
		if err = r.finish(ctx, p, next); !errors.Is(err, memory.ErrDenied) {
			return err
		}
	}
	current, due, err := r.look(ctx, p)
	if err != nil || !due {
		return err
	}
	_ = os.Remove(pending) // the database never took that one
	if err = writeTokenFile(pending); err != nil {
		return err
	}
	next, err := readTokenFile(pending)
	if err != nil {
		return err
	}
	if r.now {
		err = p.ResetPrincipalToken(ctx, r.principal, next, r.ttl)
	} else {
		err = p.RotatePrincipalToken(ctx, memory.PrincipalTokenRotation{PrincipalID: r.principal, PreviousToken: current, Token: next, TTL: r.ttl})
	}
	if err != nil {
		return err
	}
	return r.finish(ctx, p, next)
}

// look reads the token of the file and says whether to replace it. A revoked principal is meant to stay out.
func (r tokenRenewal) look(ctx context.Context, p *memory.Postgres) (current string, due bool, err error) {
	if r.now {
		return "", true, nil
	}
	if current, err = readTokenFile(r.file); err != nil {
		return "", false, err
	}
	status, err := p.PrincipalTokenStatus(ctx, r.principal, current)
	if err != nil || !status.Active {
		return "", false, err
	}
	due = time.Until(status.ExpiresAt) <= r.within
	if !due && status.NeedsRotation {
		r.warn("this token ends soon: make a new one and give it to whoever uses it (guide/principal-tokens.md)", status)
	}
	return current, due, nil
}

// finish puts next in the place of the old token once the database has it, and is ErrDenied while it has not.
func (r tokenRenewal) finish(ctx context.Context, p *memory.Postgres, next string) error {
	status, err := p.PrincipalTokenStatus(ctx, r.principal, next)
	if err != nil {
		return err
	}
	if err = os.Rename(r.file+".next", r.file); err != nil {
		return commandError{"the new token is in the .next file but could not take the place of the old one; run this again", memory.ErrUnavailable}
	}
	r.warn("this principal has a new token: whoever still uses the old one is refused (guide/principal-tokens.md)", status)
	return nil
}

func (r tokenRenewal) warn(message string, status memory.PrincipalTokenStatus) {
	slog.Warn(message, "principal", r.principal, "file", r.file, "ends", status.ExpiresAt.UTC().Format(time.RFC3339))
}

func readTokenFile(path string) (string, error) {
	raw, err := os.ReadFile(path)
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" {
		return "", commandError{"the token file is empty or cannot be read", memory.ErrUnavailable}
	}
	return token, nil
}
