package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/memory"
)

func TestGeneratePrivateTokenFileWithoutDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new-token")
	getenv := func(string) string { t.Fatal("generator read environment or connected to database"); return "" }
	if err := runArgs([]string{"--generate-token-file", path}, getenv); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || !memory.ValidPrincipalToken(strings.TrimSpace(string(raw))) {
		t.Fatal("invalid token file", err)
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("token file permissions", err)
	}
	if err := runArgs([]string{"--generate-token-file", path}, getenv); err == nil {
		t.Fatal("existing token overwritten")
	}
	after, err := os.ReadFile(path)
	if err != nil || string(raw) != string(after) {
		t.Fatal("existing credential changed", err)
	}
}

func TestRejectAmbiguousTokenCommands(t *testing.T) {
	for _, args := range [][]string{
		{"--revoke", "--rotate-token"}, {"--expires-in", "1s"}, {"--expires-in", "2161h"},
		{"--generate-token-file", "unused", "--principal", "ignored"}, {"--generate-token-file", "unused", "positional-secret"},
	} {
		if err := runArgs(args, func(string) string { t.Fatal("invalid arguments reached environment"); return "" }); err == nil {
			t.Fatal("ambiguous command accepted")
		}
	}
}

func TestUsersBecomeAsUserActions(t *testing.T) {
	got := strings.Join(grantActions("*", "Alice@Example, *"), "|")
	if got != "*|as_user:Alice@Example|as_user:*" {
		t.Fatal(got)
	}
	// A list of permissions gets the two the row policies ask for, or every call would fail.
	if got := strings.Join(grantActions("read:memories", " "), "|"); got != "read:memories|db:read|db:write" {
		t.Fatal(got)
	}
}

// Every mistake names itself, and none repeats what was typed: it may be a token.
func TestMistakesNameThemselvesAndNoValue(t *testing.T) {
	token, err := memory.NewPrincipalToken()
	if err != nil {
		t.Fatal(err)
	}
	other, err := memory.NewPrincipalToken()
	if err != nil {
		t.Fatal(err)
	}
	taken := filepath.Join(t.TempDir(), "token")
	if err := writeTokenFile(taken); err != nil {
		t.Fatal(err)
	}
	const db = "postgres://arkism_init:PRIVATE@127.0.0.1:1/arkism"
	for name, c := range map[string]struct {
		args []string
		env  map[string]string
		want string
	}{
		"mistyped option":    {[]string{"--actoins", "x"}, nil, "there is no option --actoins"},
		"token as an option": {[]string{"-" + token}, nil, "an option is not known"},
		"token as a value":   {[]string{"--expires-in", token}, nil, "the value of --expires-in"},
		"no value":           {[]string{"--principal"}, nil, "the value of --principal"},
		"extra word":         {[]string{"--principal", "p", token}, nil, "belongs to no option"},
		"two commands":       {[]string{"--revoke", "--reset-token"}, nil, "cannot be combined"},
		"lifetime":           {[]string{"--expires-in", "2161h"}, nil, "--expires-in must be"},
		"rotation and role":  {[]string{"--reset-token", "--role", "agent"}, nil, "keeps the role"},
		"file and rotation":  {[]string{"--renew-token-file", taken, "--rotate-token"}, nil, "only with --reset-token"},
		"file and more":      {[]string{"--generate-token-file", taken, "--principal", "p"}, nil, "takes no other option"},
		"file exists":        {[]string{"--generate-token-file", taken}, nil, "exists already"},
		"no folder":          {[]string{"--generate-token-file", filepath.Join(taken+"-missing", "token")}, nil, "folder of the token file"},
		"no database":        {[]string{"--revoke", "--principal", "p"}, nil, "MEMORY_DATABASE_URL is not set"},
		"no token":           {[]string{"--principal", "p"}, map[string]string{"MEMORY_DATABASE_URL": db}, "MEMORY_PRINCIPAL_TOKEN is not set"},
		"weak token":         {[]string{"--principal", "p"}, map[string]string{"MEMORY_DATABASE_URL": db, "MEMORY_PRINCIPAL_TOKEN": token + "x"}, "does not hold a generated token"},
		"no previous token":  {[]string{"--rotate-token", "--principal", "p"}, map[string]string{"MEMORY_DATABASE_URL": db, "MEMORY_PRINCIPAL_TOKEN": token}, "MEMORY_PREVIOUS_PRINCIPAL_TOKEN"},
		"same token":         {[]string{"--rotate-token", "--principal", "p"}, map[string]string{"MEMORY_DATABASE_URL": db, "MEMORY_PRINCIPAL_TOKEN": token, "MEMORY_PREVIOUS_PRINCIPAL_TOKEN": token}, "the same token"},
		"database down":      {[]string{"--rotate-token", "--principal", "p"}, map[string]string{"MEMORY_DATABASE_URL": db, "MEMORY_PRINCIPAL_TOKEN": token, "MEMORY_PREVIOUS_PRINCIPAL_TOKEN": other}, "is PostgreSQL running?"},
	} {
		err := runArgs(c.args, func(key string) string { return c.env[key] })
		if err == nil {
			t.Fatal(name, "accepted")
		}
		got := failureMessage(err)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: %q does not say %q", name, got, c.want)
		}
		if strings.Contains(got, token) || strings.Contains(got, "PRIVATE") {
			t.Errorf("%s: the message repeats a secret", name)
		}
	}
}
