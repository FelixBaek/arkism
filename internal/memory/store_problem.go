package memory

import (
	"context"
	"errors"
	"net"
	"syscall"

	"github.com/jackc/pgx/v5/pgconn"
)

// StoreProblem is a known reason the database or the file directory cannot be used, in fixed words that
// memoryd may print: it never holds an address, SQL, stored data or a driver's own message.
type StoreProblem struct {
	Problem string
	cause   error // the class (ErrUnavailable, ErrInvalid, ErrDenied or ErrNotFound) that callers test for
}

func (e *StoreProblem) Error() string { return e.Problem + ": " + e.cause.Error() }
func (e *StoreProblem) Unwrap() error { return e.cause }

// connectProblem explains a failed first connection to MEMORY_DATABASE_URL.
func connectProblem(err error) error {
	problem := "PostgreSQL at MEMORY_DATABASE_URL cannot be reached"
	var refused *pgconn.PgError
	var name *net.DNSError
	switch {
	case errors.As(err, &refused):
		switch refused.Code {
		case "28P01", "28000":
			problem = "PostgreSQL refused the user or password in MEMORY_DATABASE_URL"
		case "3D000":
			problem = "the database named in MEMORY_DATABASE_URL does not exist"
		case "53300":
			problem = "PostgreSQL has no free connection left"
		case "57P03":
			problem = "PostgreSQL is still starting or shutting down; try again"
		default:
			problem = "PostgreSQL refused the connection"
		}
		problem += " (SQLSTATE " + sqlState(refused) + ")"
	case errors.As(err, &name):
		problem = "the host in MEMORY_DATABASE_URL was not found"
	case ConnectionRefused(err):
		problem = "nothing accepts connections at the address in MEMORY_DATABASE_URL; is PostgreSQL running?"
	case errors.Is(err, context.DeadlineExceeded):
		problem = "PostgreSQL at MEMORY_DATABASE_URL did not answer in time"
	}
	return &StoreProblem{problem, ErrUnavailable}
}

// ConnectionRefused reports that nothing listens where err tried to connect. Windows reports it as 10061
// (WSAECONNREFUSED); syscall.ECONNREFUSED is a number that Go made up there and no call returns.
func ConnectionRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.Errno(10061))
}

// sqlState is a PostgreSQL error's code when it has the standard form, else "unknown".
func sqlState(err *pgconn.PgError) string {
	if err == nil || len(err.Code) != 5 {
		return "unknown"
	}
	for _, c := range err.Code {
		if (c < '0' || c > '9') && (c < 'A' || c > 'Z') {
			return "unknown"
		}
	}
	return err.Code
}
