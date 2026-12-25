package backup

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/FelixBaek/arkism/internal/host"
	"golang.org/x/sys/unix"
)

// Pin a PostgreSQL snapshot and copy blobs before resuming writers; the long
// pg_dump then runs against the pinned snapshot while writers are back up.

func init() { host.Register("backup-snapshot", snapshotMain) }

// deployment says what is backed up. The defaults of the flags are the first server's, so its backup
// job keeps working as it is; guide/backup-restore.md has the values for deploy/docker.
type deployment struct {
	container                    string   // the database
	writers                      []string // the containers that write to it and to the files
	readyURL                     string
	dbUser, dbName, passwordFile string
	owner                        int // who bundles the copies afterwards
}

// inDatabase is a docker call that runs command in the database container with the user's password
// set: from the secret file, else from the POSTGRES_PASSWORD the container was started with (one
// that trusts its own connections needs neither). The command reads the user as $2, the database
// as $3 and extra from $4 on.
func (d deployment) inDatabase(command string, extra ...string) []string {
	const login = `if [ -r "$1" ]; then PGPASSWORD="$(cat "$1")"; else PGPASSWORD="${POSTGRES_PASSWORD:-}"; fi; export PGPASSWORD; exec `
	return append([]string{"exec", "-i", d.container, "sh", "-c", login + command, "sh", d.passwordFile, d.dbUser, d.dbName}, extra...)
}

var snapshotID = regexp.MustCompile(`^[0-9A-Fa-f]+-[0-9A-Fa-f]+-[0-9]+$`)

// dockerIO says where a docker call reads and writes; nil stdout is discarded.
// capture returns stdout as text and also swallows stderr, like capture_output.
type dockerIO struct {
	stdin   io.Reader
	stdout  io.Writer
	capture bool
}

type snapshotSession interface {
	export(ctx context.Context) (string, error)
	close()
}

// Replaced in tests.
var (
	docker      = runDocker
	ready       = waitReady
	newSnapshot = openSnapshot
	chown       = os.Lchown
)

func runDocker(ctx context.Context, timeout time.Duration, dio dockerIO, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdin = dio.stdin
	var out bytes.Buffer
	if dio.capture {
		cmd.Stdout, cmd.Stderr = &out, io.Discard
	} else {
		cmd.Stdout, cmd.Stderr = dio.stdout, os.Stderr
	}
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %w", args[0], err)
	}
	return out.String(), nil
}

var readyClient = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}

func waitReady(ctx context.Context, url string) error {
	for range 30 {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		if resp, err := readyClient.Do(req); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("writers did not become ready at %s (name the API's address with --ready-url)", url)
}

// psqlSnapshot holds a read-only transaction open; its exported snapshot lives
// only until close.
type psqlSnapshot struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser
	lines chan string
}

func openSnapshot(d deployment) (snapshotSession, error) {
	cmd := exec.Command("docker", d.inDatabase(`psql -XqAt -v ON_ERROR_STOP=1 -h 127.0.0.1 -U "$2" -d "$3"`)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &psqlSnapshot{cmd: cmd, stdin: stdin, lines: make(chan string, 1)}
	go func() {
		line, _ := bufio.NewReader(stdout).ReadString('\n')
		s.lines <- line
	}()
	return s, nil
}

func (s *psqlSnapshot) export(ctx context.Context) (string, error) {
	if _, err := io.WriteString(s.stdin, "BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY; SELECT pg_export_snapshot();\n"); err != nil {
		return "", err
	}
	var line string
	select {
	case line = <-s.lines:
	case <-time.After(20 * time.Second):
		return "", errors.New("snapshot export timed out")
	case <-ctx.Done():
		return "", ctx.Err()
	}
	snapshot := strings.TrimSpace(line)
	if !snapshotID.MatchString(snapshot) {
		return "", errors.New("snapshot export failed")
	}
	return snapshot, nil
}

func (s *psqlSnapshot) close() {
	s.stdin.Close()
	done := make(chan struct{})
	go func() { s.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		s.cmd.Process.Kill()
		<-done
	}
}

// copyTree is shutil.copytree with copy2 and symlinks=True: dst must not exist,
// links stay links, and modes and times are kept.
func copyTree(ctx context.Context, src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o777); err != nil {
		return err
	}
	if err := os.Mkdir(dst, 0o777); err != nil {
		return err
	}
	entries, err := os.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		from, to := filepath.Join(src, entry.Name()), filepath.Join(dst, entry.Name())
		switch {
		case entry.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(from)
			if err == nil {
				err = os.Symlink(target, to)
			}
			if err == nil {
				err = copyStat(from, to, false)
			}
			if err != nil {
				return err
			}
		case entry.IsDir():
			if err := copyTree(ctx, from, to); err != nil {
				return err
			}
		case !entry.Type().IsRegular():
			return fmt.Errorf("%s: special file", from) // never block on a FIFO while writers are stopped
		default:
			if err := copyFile(from, to); err != nil {
				return err
			}
		}
	}
	return copyStat(src, dst, true)
}

func copyFile(from, to string) error {
	source, err := os.Open(from)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return err
	}
	_, err = io.Copy(target, source)
	if cerr := target.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return copyStat(from, to, true)
}

// copyStat copies times and, unless the target is a link (Linux has no lchmod), mode bits.
func copyStat(from, to string, follow bool) error {
	var st unix.Stat_t
	flags := 0
	if follow {
		if err := unix.Stat(from, &st); err != nil {
			return &os.PathError{Op: "stat", Path: from, Err: err}
		}
	} else {
		flags = unix.AT_SYMLINK_NOFOLLOW
		if err := unix.Lstat(from, &st); err != nil {
			return &os.PathError{Op: "lstat", Path: from, Err: err}
		}
	}
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, to, []unix.Timespec{st.Atim, st.Mtim}, flags); err != nil {
		return &os.PathError{Op: "utime", Path: to, Err: err}
	}
	if !follow {
		return nil
	}
	if err := unix.Chmod(to, st.Mode&07777); err != nil {
		return &os.PathError{Op: "chmod", Path: to, Err: err}
	}
	return nil
}

// capture stops writers, pins a snapshot and copies blobs, restarts writers, then
// dumps the pinned snapshot. Writers are restarted on every failure, on a context
// that the caller's cancellation (a signal) does not reach.
func capture(ctx context.Context, d deployment, blobRoot, output, snapshotRoot string, stdout io.Writer) (err error) {
	if err := ready(ctx, d.readyURL); err != nil {
		return err
	}
	if err := requireRunning(ctx, append(append([]string{}, d.writers...), d.container)); err != nil {
		return err
	}
	var snapshot snapshotSession
	stopped := true
	defer func() {
		if stopped {
			cleanup := context.Background()
			if _, rerr := docker(cleanup, time.Minute, dockerIO{}, append([]string{"start"}, d.writers...)...); rerr != nil {
				err = rerr
			} else if rerr := ready(cleanup, d.readyURL); rerr != nil {
				err = rerr
			}
		}
		if snapshot != nil {
			snapshot.close()
		}
	}()
	started := time.Now()
	if _, err := docker(ctx, 90*time.Second, dockerIO{}, append([]string{"stop", "--time", "30"}, d.writers...)...); err != nil {
		return err
	}
	if snapshot, err = newSnapshot(d); err != nil {
		return err
	}
	identity, err := snapshot.export(ctx)
	if err != nil {
		return err
	}
	// Copies have independent inodes: subsequent expiry cannot alter this backup.
	if err := copyTree(ctx, blobRoot, snapshotRoot); err != nil {
		return err
	}
	if err := chown(snapshotRoot, d.owner, d.owner); err != nil {
		return err
	}
	children, err := os.ReadDir(snapshotRoot)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := chown(filepath.Join(snapshotRoot, child.Name()), d.owner, d.owner); err != nil {
			return err
		}
	}
	if _, err := docker(ctx, time.Minute, dockerIO{}, append([]string{"start"}, d.writers...)...); err != nil {
		return err
	}
	if err := ready(ctx, d.readyURL); err != nil {
		return err
	}
	stopped = false
	fmt.Fprintf(stdout, "writers resumed after %.1fs\n", time.Since(started).Seconds())
	target, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	err = os.Chmod(output, 0o600)
	if err == nil {
		_, err = docker(ctx, 1080*time.Second, dockerIO{stdout: target},
			d.inDatabase(`pg_dump -Fc -h 127.0.0.1 -U "$2" -d "$3" --snapshot="$4"`, identity)...)
	}
	if cerr := target.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	source, err := os.Open(output)
	if err != nil {
		return err
	}
	_, err = docker(ctx, time.Minute, dockerIO{stdin: source}, "exec", "-i", d.container, "pg_restore", "--list")
	source.Close()
	if err != nil {
		return err
	}
	return chown(output, d.owner, d.owner)
}

func requireRunning(ctx context.Context, names []string) error {
	for _, name := range names {
		running, err := docker(ctx, time.Minute, dockerIO{capture: true}, "inspect", "-f", "{{.State.Running}}", name)
		if err != nil {
			return fmt.Errorf("container %s (name yours with --container and --writer): %w", name, err)
		}
		if strings.TrimSpace(running) != "true" {
			return fmt.Errorf("backup requires running containers, and %s is not running", name)
		}
	}
	return nil
}

func snapshotMain(args []string, _ io.Reader, stdout, stderr io.Writer) int {
	fs := flags("backup-snapshot", stderr)
	var d deployment
	fs.StringVar(&d.container, "container", "", "database container")
	blobRoot := fs.String("blob-root", "", "live blob directory")
	output := fs.String("output", "", "new pg_dump file")
	snapshotRoot := fs.String("snapshot-root", "", "new blob copy directory")
	writers := []string{"arkism-prod-api-1", "arkism-prod-worker-1"}
	fs.Func("writer", "API or worker container to pause while the files are copied; repeat it for each one (default "+strings.Join(writers, " and ")+")", func(name string) error {
		d.writers = append(d.writers, name)
		return nil
	})
	fs.StringVar(&d.readyURL, "ready-url", host.DefaultURL+"/readyz", "answers 200 when the API is ready")
	fs.StringVar(&d.dbUser, "db-user", "supabase_admin", "database superuser")
	fs.StringVar(&d.dbName, "db-name", "arkism", "database")
	fs.StringVar(&d.passwordFile, "db-password-file", "/run/secrets/postgres_password", "file in the database container with that user's password; without it the container's POSTGRES_PASSWORD is used")
	fs.IntVar(&d.owner, "owner", 65532, "user id that owns the copies and runs backup-bundle create next; 0 for root")
	if code := parse(fs, args, "container", "blob-root", "output", "snapshot-root"); code >= 0 {
		return code
	}
	if d.writers == nil {
		d.writers = writers
	}
	unix.Umask(0o077)
	// A signal cancels the step in flight; capture still restarts the writers.
	var signum atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(signals)
	go func() {
		if sig, ok := <-signals; ok {
			signum.Store(int32(sig.(syscall.Signal)))
			cancel()
		}
	}()
	err := capture(ctx, d, *blobRoot, *output, *snapshotRoot, stdout)
	if sig := signum.Load(); sig != 0 {
		return 128 + int(sig)
	}
	if err != nil {
		fmt.Fprintln(stderr, "backup snapshot failed:", err)
		return 1
	}
	return 0
}
