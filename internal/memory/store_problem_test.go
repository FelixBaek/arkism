//go:build linux || windows

package memory

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// The reasons memoryd prints are fixed words: they name the setting and keep the driver's text, which may
// hold an address or a password, out.
func TestStoreProblemsNameTheSettingWithoutRawText(t *testing.T) {
	const raw = "postgres://user:pw@db.internal/x"
	for want, err := range map[string]error{
		"user or password":         &pgconn.PgError{Code: "28P01", Message: raw},
		"does not exist":           &pgconn.PgError{Code: "3D000", Message: raw},
		"SQLSTATE unknown":         &pgconn.PgError{Code: "pw';--", Message: raw},
		"was not found":            &net.DNSError{Err: raw, Name: raw},
		"is PostgreSQL running":    fmt.Errorf("%s: %w", raw, syscall.ECONNREFUSED),
		"nothing accepts":          fmt.Errorf("%s: %w", raw, syscall.Errno(10061)), // on Windows
		"did not answer in time":   fmt.Errorf("%s: %w", raw, context.DeadlineExceeded),
		"cannot be reached":        errors.New(raw),
		"is not a PostgreSQL addr": func() error { _, err := NewPostgres(context.Background(), "not an address pw@"); return err }(),
	} {
		got := err
		var known *StoreProblem
		if !errors.As(err, &known) {
			got = connectProblem(err)
		}
		if !strings.Contains(got.Error(), want) || strings.Contains(got.Error(), "pw") || !errors.Is(got, ErrUnavailable) {
			t.Errorf("%q: %v", want, got)
		}
	}
	dir := t.TempDir()
	open, file := filepath.Join(dir, "open"), filepath.Join(dir, "file")
	if err := errors.Join(os.Mkdir(open, 0o700), blobChmod(t, open, 0o755), os.WriteFile(file, nil, 0o600)); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{filepath.Join(dir, "missing"): "does not exist", open: "chmod 700", file: "is not a directory"} {
		err := blobStore{dir: path}.locked(context.Background(), func(*lockedBlobs) error { return nil })
		var problem *StoreProblem
		if !errors.As(err, &problem) || !strings.Contains(problem.Problem, want) || strings.Contains(problem.Problem, dir) {
			t.Errorf("%s: %v", want, err)
		}
	}
}
