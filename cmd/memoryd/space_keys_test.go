package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"

	"github.com/FelixBaek/arkism/internal/memory"
)

func envOf(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestSpaceKeysFromEnv(t *testing.T) {
	archive := hex.EncodeToString(bytes.Repeat([]byte{1}, 32))
	kek := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	previous := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))
	derived, _ := memory.DeriveSpaceKEK(bytes.Repeat([]byte{1}, 32))
	fromDerived, _ := memory.NewSpaceKeys(derived)
	fromKEK, _ := memory.NewSpaceKeys(bytes.Repeat([]byte{2}, 32))

	if k, err := spaceKeysFromEnv(envOf(nil)); err != nil || k != nil {
		t.Fatal("no key set", k, err)
	}
	if k, err := spaceKeysFromEnv(envOf(map[string]string{"MEMORY_SESSION_ARCHIVE_KEY": archive})); err != nil || k.CurrentKEKID() != fromDerived.CurrentKEKID() {
		t.Fatal("derived KEK", err)
	}
	if k, err := spaceKeysFromEnv(envOf(map[string]string{"MEMORY_SESSION_ARCHIVE_KEY": archive, "MEMORY_KEK": kek, "MEMORY_KEK_PREVIOUS": previous})); err != nil || k.CurrentKEKID() != fromKEK.CurrentKEKID() {
		t.Fatal("MEMORY_KEK wins", err)
	}
	for name, env := range map[string]map[string]string{
		"bad kek":            {"MEMORY_KEK": "short"},
		"bad archive":        {"MEMORY_SESSION_ARCHIVE_KEY": "zz"},
		"previous alone":     {"MEMORY_SESSION_ARCHIVE_KEY": archive, "MEMORY_KEK_PREVIOUS": previous},
		"bad previous value": {"MEMORY_KEK": kek, "MEMORY_KEK_PREVIOUS": "!!"},
	} {
		if _, err := spaceKeysFromEnv(envOf(env)); err == nil {
			t.Fatal(name, "accepted")
		} else if strings.Contains(err.Error(), "short") || strings.Contains(err.Error(), archive) {
			t.Fatal(name, "error echoes the key")
		}
	}
}

type stubRewrapper struct{ report memory.SpaceKeyRewrap }

func (s stubRewrapper) RewrapSpaceKeys(context.Context) (memory.SpaceKeyRewrap, error) {
	return s.report, nil
}

func TestRewrapSpaceKeysReportsAndFailsOnUnopenedKeys(t *testing.T) {
	var out bytes.Buffer
	if err := rewrapSpaceKeys(context.Background(), stubRewrapper{memory.SpaceKeyRewrap{KEKID: "0123456789abcdef", Rewrapped: 2, Current: 1}}, &out); err != nil ||
		!strings.Contains(out.String(), `"rewrapped":2`) {
		t.Fatal(out.String(), err)
	}
	if err := rewrapSpaceKeys(context.Background(), stubRewrapper{memory.SpaceKeyRewrap{Failed: 1}}, &out); err == nil {
		t.Fatal("unopened keys reported success")
	}
}

func TestRewrapSpaceKeysWarnsWhenThereIsNoKey(t *testing.T) {
	var out, logs bytes.Buffer
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(before) })
	if err := rewrapSpaceKeys(context.Background(), stubRewrapper{memory.SpaceKeyRewrap{Current: 1}}, &out); err != nil || logs.Len() != 0 {
		t.Fatal("a finished rotation warned", logs.String(), err)
	}
	if err := rewrapSpaceKeys(context.Background(), stubRewrapper{}, &out); err != nil || !strings.Contains(logs.String(), "no encrypted space") {
		t.Fatal("no key and no warning", logs.String(), err)
	}
}
