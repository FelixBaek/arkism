// memory-principal provisions canonical permissions with an init connection.
// Secrets are accepted only through the environment and are never printed.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

func main() {
	if err := run(); err != nil {
		slog.Error("principal update failed: " + failureMessage(err))
		os.Exit(1)
	}
}

func run() error {
	return runArgs(os.Args[1:], os.Getenv)
}

// commandError is a mistake in the options, the environment or the token file, in words that never repeat
// what was given: a token is easily typed in the wrong place.
type commandError struct {
	message string
	class   error
}

func (e commandError) Error() string { return e.message + ": " + e.class.Error() }
func (e commandError) Unwrap() error { return e.class }

func usageError(message string) error { return commandError{message, memory.ErrInvalid} }

// failureMessage says what to change, in fixed words only. The database's own message is left out,
// because it may hold what was sent to it.
func failureMessage(err error) string {
	var command commandError
	if errors.As(err, &command) {
		return command.message
	}
	var problem *memory.StoreProblem
	if errors.As(err, &problem) {
		return problem.Problem
	}
	if errors.Is(err, memory.ErrInvalid) {
		return "an option or a token is missing or not allowed; --help lists the options"
	}
	return "the database did not answer or refused the change; if it happens again, look at the PostgreSQL log"
}

var (
	optionName  = regexp.MustCompile(`^[a-z]+(-[a-z]+)*$`)
	namedOption = regexp.MustCompile(`(?:argument: |for flag |for )-([a-z-]+)(?::|$)`)
)

// optionProblem explains options that cannot be read. It names an option but no value, and an unknown
// option only when it reads like one.
func optionProblem(flags *flag.FlagSet, err error) error {
	if name, unknown := strings.CutPrefix(err.Error(), "flag provided but not defined: -"); unknown {
		if len(name) <= 30 && optionName.MatchString(name) {
			return usageError("there is no option --" + name + "; --help lists the options")
		}
		return usageError("an option is not known; --help lists the options")
	}
	for _, found := range namedOption.FindAllStringSubmatch(err.Error(), -1) {
		if flags.Lookup(found[1]) != nil {
			return usageError("the value of --" + found[1] + " is missing or not allowed; --help lists the options")
		}
	}
	return usageError("the options cannot be read; --help lists them")
}

// command is what the options ask for.
type command struct {
	principal, role, organization, project, actions, users string
	generate, renew                                        string
	revoke, rotate, reset, status                          bool
	ttl, within                                            time.Duration
}

func runArgs(args []string, getenv func(string) string) error {
	var c command
	flags := flag.NewFlagSet("memory-principal", flag.ContinueOnError)
	flags.SetOutput(io.Discard) // Parse errors must not echo a mistyped secret.
	flags.StringVar(&c.principal, "principal", "", "stable principal ID")
	flags.StringVar(&c.role, "role", "", "human, agent, service, pipeline, or classifier")
	flags.StringVar(&c.organization, "organization", "", "organization/workspace ID")
	flags.StringVar(&c.project, "project", "", "project ID")
	flags.StringVar(&c.actions, "actions", "", "comma-separated explicit permissions, or * for every one; replaces project grant. A list also gets db:read and db:write, without which the database shows and stores nothing")
	flags.StringVar(&c.users, "users", "", "comma-separated user ids whose user scopes this principal may act in, or * for every user (project administrator); part of the project grant")
	flags.BoolVar(&c.revoke, "revoke", false, "disable this principal across all projects")
	flags.BoolVar(&c.rotate, "rotate-token", false, "replace current token; requires MEMORY_PREVIOUS_PRINCIPAL_TOKEN")
	flags.BoolVar(&c.reset, "reset-token", false, "replace a lost token without the old one; keeps the grants and lets a revoked principal in again")
	flags.BoolVar(&c.status, "token-status", false, "inspect current token lifecycle; no raw secret or digest output")
	flags.DurationVar(&c.ttl, "expires-in", memory.MaxPrincipalTokenTTL, "new token lifetime (1m..2160h); does not refresh existing tokens")
	flags.StringVar(&c.generate, "generate-token-file", "", "generate a 256-bit token into a new private file; no DB connection")
	flags.StringVar(&c.renew, "renew-token-file", "", "replace the token in this file before it ends (see --renew-within) and write the new one there; with --reset-token at once, whatever the file holds")
	flags.DurationVar(&c.within, "renew-within", 30*24*time.Hour, "with --renew-token-file: replace a token that ends within this time")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			flags.SetOutput(os.Stdout)
			flags.PrintDefaults()
			return nil
		}
		return optionProblem(flags, err)
	}
	if flags.NArg() != 0 {
		return usageError("there is a word that belongs to no option; put a * in quotes and separate a list with commas, without spaces")
	}
	if err := c.check(); err != nil {
		return err
	}
	if c.generate != "" {
		if flags.NFlag() != 1 {
			return usageError("--generate-token-file takes no other option")
		}
		return writeTokenFile(c.generate)
	}
	if err := checkEnvironment(getenv, c); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	p, err := memory.NewPostgres(ctx, getenv("MEMORY_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer p.Close()
	if err = p.CheckPrincipalAdmin(ctx); err != nil {
		return err
	}
	return c.execute(ctx, p, getenv("MEMORY_PRINCIPAL_TOKEN"), getenv("MEMORY_PREVIOUS_PRINCIPAL_TOKEN"))
}

// check refuses options that do not belong together.
func (c command) check() error {
	switch {
	case !exclusivePrincipalMode(c.revoke, c.rotate, c.reset, c.status), c.renew != "" && (c.revoke || c.rotate || c.status):
		return usageError("--revoke, --rotate-token, --reset-token and --token-status cannot be combined, and --renew-token-file only with --reset-token")
	case c.ttl < time.Minute || c.ttl > memory.MaxPrincipalTokenTTL:
		return usageError("--expires-in must be from 1m to 2160h")
	case (c.rotate || c.reset || c.renew != "") && c.role+c.organization+c.project+c.actions+c.users != "":
		return usageError("a new token keeps the role and the grants; change those with a command of its own")
	}
	return nil
}

func (c command) execute(ctx context.Context, p *memory.Postgres, token, previous string) error {
	switch {
	case c.revoke:
		return p.SetPrincipalActive(ctx, c.principal, false)
	case c.status:
		out, err := p.PrincipalTokenStatus(ctx, c.principal, token)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	case c.renew != "":
		return tokenRenewal{principal: c.principal, file: c.renew, within: c.within, ttl: c.ttl, now: c.reset}.run(ctx, p)
	case c.rotate:
		return p.RotatePrincipalToken(ctx, memory.PrincipalTokenRotation{PrincipalID: c.principal, PreviousToken: previous, Token: token, TTL: c.ttl})
	case c.reset:
		return p.ResetPrincipalToken(ctx, c.principal, token, c.ttl)
	}
	return provision(ctx, p, memory.PrincipalGrant{PrincipalID: c.principal, Role: c.role, Token: token, OrganizationID: c.organization, ProjectID: c.project, Actions: grantActions(c.actions, c.users), TokenTTL: c.ttl})
}

// provision stores the grant. A worker sees only the projects it has a grant in, so a project without one
// works but is never indexed: say so here, where it can be mended.
func provision(ctx context.Context, p *memory.Postgres, grant memory.PrincipalGrant) error {
	if err := p.ProvisionPrincipal(ctx, grant); err != nil {
		return err
	}
	if worker, here, err := p.ProjectWorker(ctx, grant.OrganizationID, grant.ProjectID); err == nil && !here {
		fmt.Fprintf(os.Stderr, `Saved. No worker has access to project %q yet, so its memories cannot be found by meaning and its background jobs wait.
Register the worker in this project too, with its own token in MEMORY_PRINCIPAL_TOKEN:
  memory-principal --principal '%s' --role service --organization '%s' --project '%s' --actions '*'
`, grant.ProjectID, cmp.Or(worker, "worker"), grant.OrganizationID, grant.ProjectID)
	}
	return nil
}

// checkEnvironment finds a missing or unusable value before the database is asked.
func checkEnvironment(getenv func(string) string, c command) error {
	if strings.TrimSpace(getenv("MEMORY_DATABASE_URL")) == "" {
		return usageError("MEMORY_DATABASE_URL is not set; it needs the connection of the arkism_init role")
	}
	if c.revoke || c.renew != "" { // no token in the environment
		return nil
	}
	token, previous := getenv("MEMORY_PRINCIPAL_TOKEN"), getenv("MEMORY_PREVIOUS_PRINCIPAL_TOKEN")
	switch {
	case token == "":
		return usageError("MEMORY_PRINCIPAL_TOKEN is not set")
	case !c.status && !memory.ValidPrincipalToken(token): // the status of an older token may still be read
		return usageError("MEMORY_PRINCIPAL_TOKEN does not hold a generated token; make one with --generate-token-file FILE and use the content of that file, without a line break")
	case c.rotate && previous == "":
		return usageError("--rotate-token needs the token it replaces in MEMORY_PREVIOUS_PRINCIPAL_TOKEN; use --reset-token if that one is lost")
	case c.rotate && previous == token:
		return usageError("MEMORY_PRINCIPAL_TOKEN and MEMORY_PREVIOUS_PRINCIPAL_TOKEN hold the same token")
	}
	return nil
}

// grantActions joins the explicit permissions with one as_user:<id> action per --users entry.
// A principal reaches the project-level scope and its own user scope with its permissions alone.
// A list that names its permissions also gets the two the row policies ask for: without db:read no row is
// visible, and without db:write even a read fails, because it leaves an audit row. They open nothing by
// themselves: the service checks the named permission of every call.
func grantActions(actions, users string) []string {
	out := strings.Split(actions, ",")
	if !slices.ContainsFunc(out, func(action string) bool { return strings.TrimSpace(action) == "*" }) {
		out = append(out, "db:read", "db:write")
	}
	if strings.TrimSpace(users) == "" {
		return out
	}
	for _, user := range strings.Split(users, ",") {
		out = append(out, memory.AsUserAction+strings.TrimSpace(user))
	}
	return out
}

func exclusivePrincipalMode(enabled ...bool) bool {
	count := 0
	for _, value := range enabled {
		if value {
			count++
		}
	}
	return count <= 1
}

func writeTokenFile(path string) error {
	token, err := memory.NewPrincipalToken()
	if err != nil {
		return err
	}
	f, err := openTokenFile(path)
	if err != nil {
		return commandError{tokenFileProblem(err), memory.ErrUnavailable}
	}
	_, err = f.WriteString(token + "\n")
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(path)
		return commandError{"the token file could not be written; is the disk full?", memory.ErrUnavailable}
	}
	return nil
}

func tokenFileProblem(err error) string {
	switch {
	case errors.Is(err, fs.ErrExist):
		return "the token file exists already and is never overwritten; give a new name"
	case errors.Is(err, fs.ErrNotExist):
		return "the folder of the token file does not exist"
	case errors.Is(err, fs.ErrPermission):
		return "this user may not create the token file there"
	}
	return "the token file cannot be created"
}
