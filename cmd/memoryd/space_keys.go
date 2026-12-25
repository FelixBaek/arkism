package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"time"

	"github.com/FelixBaek/arkism/internal/memory"
)

// spaceKeysFromEnv builds the KEKs that open encrypted spaces:
//
//   - MEMORY_KEK (base64, 32 bytes) is the current KEK when set;
//   - otherwise the KEK is derived from MEMORY_SESSION_ARCHIVE_KEY (hex, 32 bytes) by HKDF, so the
//     desktop app and Docker image, which already make that key, need no new secret;
//   - with MEMORY_KEK set, the derived KEK stays as a previous one, and MEMORY_KEK_PREVIOUS
//     (base64) adds one more, so rows wrapped before a rotation still open.
//
// Neither key set returns nil: encrypted spaces cannot be turned on, read or written.
func spaceKeysFromEnv(getenv func(string) string) (*memory.SpaceKeys, error) {
	var derived []byte
	if raw := getenv("MEMORY_SESSION_ARCHIVE_KEY"); raw != "" {
		archive, err := hex.DecodeString(raw)
		if err != nil || len(archive) != 32 {
			return nil, daemonUsageError{"MEMORY_SESSION_ARCHIVE_KEY must be 32 bytes of hex"}
		}
		if derived, err = memory.DeriveSpaceKEK(archive); err != nil {
			return nil, err
		}
	}
	current, err := envKEK(getenv, "MEMORY_KEK")
	if err != nil {
		return nil, err
	}
	previous, err := envKEK(getenv, "MEMORY_KEK_PREVIOUS")
	if err != nil {
		return nil, err
	}
	if current == nil {
		if previous != nil {
			return nil, daemonUsageError{"MEMORY_KEK_PREVIOUS needs MEMORY_KEK"}
		}
		if derived == nil {
			return nil, nil
		}
		return memory.NewSpaceKeys(derived)
	}
	older := [][]byte{}
	for _, key := range [][]byte{previous, derived} {
		if key != nil {
			older = append(older, key)
		}
	}
	return memory.NewSpaceKeys(current, older...)
}

func envKEK(getenv func(string) string, name string) ([]byte, error) {
	raw := getenv(name)
	if raw == "" {
		return nil, nil
	}
	key, err := memory.ParseSpaceKEK(raw)
	if err != nil {
		return nil, daemonUsageError{name + " must be 32 bytes of base64"}
	}
	return key, nil
}

// runDaemonRewrapKeys moves every namespace key to the current KEK and prints the counts as JSON.
// It runs on the schema owner's connection; rows no held KEK opens are counted as failed.
func runDaemonRewrapKeys(ctx context.Context, pg *memory.Postgres, cfg daemonOptions, standalone string) error {
	return rewrapSpaceKeys(ctx, pg, os.Stdout)
}

type spaceKeyRewrapper interface {
	RewrapSpaceKeys(context.Context) (memory.SpaceKeyRewrap, error)
}

func rewrapSpaceKeys(ctx context.Context, store spaceKeyRewrapper, out io.Writer) error {
	op, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	report, err := store.RewrapSpaceKeys(op)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(out).Encode(report); err != nil {
		return err
	}
	if report.Failed > 0 {
		return daemonUsageError{"some namespace keys open under no held KEK; set MEMORY_KEK_PREVIOUS to the key they were wrapped with, or MEMORY_SESSION_ARCHIVE_KEY when it came from that"}
	}
	if report.Rewrapped+report.Current == 0 {
		slog.Warn("this database has no encrypted space, so no key was re-wrapped; if there should be one, check MEMORY_DATABASE_URL")
	}
	return nil
}
