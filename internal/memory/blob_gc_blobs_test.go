//go:build linux || windows

package memory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func blobGCFixture(t *testing.T, repo Repository) *fixture {
	t.Helper()
	f := newFixture(t)
	f.svc.Repo = repo
	f.svc.BlobDirectory = blobTestDir(t)
	f.auth.actors[f.work] = actor("storage-maintainer", "service", false, "maintain")
	if err := f.svc.CheckBlobStorage(testCtx); err != nil {
		t.Fatal(err)
	}
	return f
}
func exerciseBlobGC(t *testing.T, repo Repository) {
	f := blobGCFixture(t, repo)
	body := []byte("shared gc survivor")
	var sources []FileIngestResult
	for _, scope := range []Scope{scopeA, scopeB} {
		out, e := f.svc.IngestFile(testCtx, f.human, FileIngestInput{Source: sourceInput(CreateInput{Scope: scope}), Artifact: FileArtifactSpec{Kind: "code", MIME: "text/plain"}}, body)
		if e != nil {
			t.Fatal(e)
		}
		sources = append(sources, out)
	}
	for i := range 70 {
		if e := os.WriteFile(filepath.Join(f.svc.BlobDirectory, ".upload-"+ID()), []byte("abandoned bytes"), 0600); e != nil {
			t.Fatal(e)
		}
		// Metadata-only rows exercise pagination after unlink and process loss.
		row := Record{ID: ContentHash(fmt.Sprint("missing", i)), Scope: blobScope(), Kind: "blob", Status: JobStatusPending, Revision: 1, Blob: &blobMetadata{}}
		if i%2 == 0 {
			row.Status = statusActive
		}
		if e := repo.Insert(testCtx, colBlobs, row); e != nil {
			t.Fatal(e)
		}
	}
	for i := range 3 {
		orphan := fmt.Sprint("orphan", i)
		if e := os.WriteFile(filepath.Join(f.svc.BlobDirectory, ContentHash(orphan)), []byte(orphan), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(filepath.Join(f.svc.BlobDirectory, ".binding-"+ID()), []byte("partial marker"), 0600); e != nil {
		t.Fatal(e)
	}
	result, e := f.svc.CollectBlobGarbage(testCtx, f.work)
	if e != nil || result.ReferencedFiles != 1 || result.CollectedBlobs != 73 || result.TemporaryFilesRemoved != 71 {
		t.Fatal("garbage collection", result, e)
	}
	for _, out := range sources {
		got, e := f.svc.ReadArtifact(testCtx, f.human, out.Source.Scope, out.Source.ID, out.Artifact.ID)
		if e != nil || string(got) != string(body) {
			t.Fatal("shared file lost", e)
		}
	}
	entries, e := os.ReadDir(f.svc.BlobDirectory)
	if e != nil || len(entries) != 3 {
		t.Fatal("residue remains", len(entries), e)
	}
	result, e = f.svc.CollectBlobGarbage(testCtx, f.work)
	if e != nil || result.CollectedBlobs != 0 || result.TemporaryFilesRemoved != 0 {
		t.Fatal("replay not idempotent", result, e)
	}
}
func TestBlobGC(t *testing.T) { exerciseBlobGC(t, newFakeRepo()) }

func TestBlobGCRefuses(t *testing.T) {
	for _, scenario := range []string{"denied", "human", "agent", "pipeline", "wrong_scope", "revoked", "changed_actor", "audit", "unknown_commit", "wrong_root", "unknown", "symlink", "hardlink", "permissions", "directory", "large_temp", "malformed_temp"} {
		t.Run(scenario, func(t *testing.T) {
			f := blobGCFixture(t, newFakeRepo())
			originalRoot := f.svc.BlobDirectory
			name := ContentHash("orphan")
			if e := os.WriteFile(filepath.Join(f.svc.BlobDirectory, name), []byte("orphan"), 0600); e != nil {
				t.Fatal(e)
			}
			token := f.work
			switch scenario {
			case "denied":
				token = "unknown"
			case "human", "agent", "pipeline":
				f.auth.actors[f.work] = actor("operator", scenario, false, "maintain")
			case "wrong_scope":
				a := f.auth.actors[f.work]
				a.wrongScope = true
				f.auth.actors[f.work] = a
			case "revoked", "changed_actor":
				f.svc.Auth = &blobGCPolicy{Authorizer: f.auth, change: scenario == "changed_actor"}
			case "audit":
				f.svc.Repo = artifactAuditFailure{f.svc.Repo}
			case "unknown_commit":
				f.svc.Repo = artifactCommitUnknown{f.svc.Repo}
			case "wrong_root":
				f.svc.BlobDirectory = blobTestDir(t)
			default:
				path := filepath.Join(f.svc.BlobDirectory, name)
				if e := os.Remove(path); e != nil {
					t.Fatal(e)
				}
				name = ".upload-" + ID()
				path = filepath.Join(f.svc.BlobDirectory, name)
				switch scenario {
				case "unknown":
					name = "unknown-file"
					path = filepath.Join(f.svc.BlobDirectory, name)
				case "malformed_temp":
					name = ".upload-ABC"
					path = filepath.Join(f.svc.BlobDirectory, name)
				}
				if scenario == "directory" {
					if e := os.Mkdir(path, 0700); e != nil {
						t.Fatal(e)
					}
				} else if scenario == "symlink" {
					if e := blobSymlink(t, ".database", path); e != nil {
						t.Fatal(e)
					}
				} else if scenario == "hardlink" {
					if e := os.Link(filepath.Join(f.svc.BlobDirectory, ".database"), path); e != nil {
						t.Fatal(e)
					}
				} else {
					if e := os.WriteFile(path, []byte("residue"), 0600); e != nil {
						t.Fatal(e)
					}
					if scenario == "permissions" {
						if e := blobChmod(t, path, 0644); e != nil {
							t.Fatal(e)
						}
					}
					if scenario == "large_temp" {
						if e := os.Truncate(path, (200<<20)+2); e != nil {
							t.Fatal(e)
						}
					}
				}
			}
			_, e := f.svc.CollectBlobGarbage(testCtx, token)
			if e == nil {
				t.Fatal("unsafe collection accepted")
			}
			if _, e = os.Lstat(filepath.Join(originalRoot, name)); e != nil {
				t.Fatal("refused item lost", e)
			}
		})
	}
}

type blobGCPolicy struct {
	Authorizer
	calls  int
	change bool
}

func (p *blobGCPolicy) Authorize(ctx context.Context, token string, in Authorization) (Decision, error) {
	d, e := p.Authorizer.Authorize(ctx, token, in)
	p.calls++
	if p.calls > 1 {
		if p.change {
			d.PrincipalID = "different-maintainer"
		} else {
			d.Allowed = false
		}
	}
	return d, e
}

func TestBlobGCWaitsForWriter(t *testing.T) {
	f := blobGCFixture(t, newFakeRepo())
	ctx, cancel := context.WithTimeout(testCtx, 100*time.Millisecond)
	defer cancel()
	err := f.svc.withBlobs(testCtx, func(b *lockedBlobs) error {
		name := ".upload-" + ID()
		if e := os.WriteFile(filepath.Join(f.svc.BlobDirectory, name), []byte("in progress"), 0600); e != nil {
			return e
		}
		if _, e := f.svc.CollectBlobGarbage(ctx, f.work); !errors.Is(e, context.DeadlineExceeded) {
			t.Fatal("ignored writer lock/cancellation", e)
		}
		if _, e := b.root.Stat(name); e != nil {
			t.Fatal("in-flight temp lost", e)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// No age threshold: releasing the shared lock proves the writer is gone.
	result, err := f.svc.CollectBlobGarbage(testCtx, f.work)
	if err != nil || result.TemporaryFilesRemoved != 1 {
		t.Fatal(result, err)
	}
}

func TestBlobGCAuditOmitsNames(t *testing.T) {
	f := blobGCFixture(t, newFakeRepo())
	name := ContentHash("orphan")
	if e := os.WriteFile(filepath.Join(f.svc.BlobDirectory, name), []byte("orphan"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := f.svc.CollectBlobGarbage(testCtx, f.work); e != nil {
		t.Fatal(e)
	}
	for _, r := range f.repo.store["audit_events"] {
		if strings.Contains(structuredText(r), name) || strings.Contains(structuredText(r), "orphan") {
			t.Fatal("file identity leaked to audit")
		}
	}
}

type heldBlobRepo struct {
	Repository
	digest string
}
type heldBlobTx struct {
	Tx
	digest string
}

func (r heldBlobRepo) Transaction(ctx context.Context, fn func(context.Context, Tx) error) error {
	return r.Repository.Transaction(ctx, func(ctx context.Context, tx Tx) error { return fn(ctx, heldBlobTx{tx, r.digest}) })
}

func (x heldBlobTx) CheckArtifactPrivacyHold(ctx context.Context, digest string) error {
	if digest == x.digest {
		return ErrConflict
	}
	return x.Tx.CheckArtifactPrivacyHold(ctx, digest)
}

// A file on legal hold stays, and neither it nor one that cannot be removed keeps the others.
func TestReleasedBlobsThatStayDoNotKeepTheOthers(t *testing.T) {
	f := blobGCFixture(t, newFakeRepo())
	var digests []string
	for i := range 4 {
		body := []byte(fmt.Sprint("released", i))
		digest := ContentHash(string(body))
		digests = append(digests, digest)
		if err := os.WriteFile(filepath.Join(f.svc.BlobDirectory, digest), body, 0600); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.Repo.Insert(testCtx, colBlobs, Record{ID: digest, Scope: blobScope(), Kind: "blob", Status: statusActive, Revision: 1, Blob: &blobMetadata{Bytes: int64(len(body))}}); err != nil {
			t.Fatal(err)
		}
	}
	slices.Sort(digests)
	left := func() (names []string) {
		for _, digest := range digests {
			if _, err := os.Lstat(filepath.Join(f.svc.BlobDirectory, digest)); err == nil {
				names = append(names, digest)
			}
		}
		return names
	}
	f.svc.Repo = heldBlobRepo{f.svc.Repo, digests[0]}
	if _, err := f.svc.CollectReleasedBlobs(testCtx, f.human, ""); !errors.Is(err, ErrDenied) || len(left()) != 4 {
		t.Fatal("a person's token cleaned the file store", err, left())
	}
	broken := filepath.Join(f.svc.BlobDirectory, digests[1])
	if err := os.Chmod(broken, 0644); err != nil {
		t.Fatal(err)
	}
	next, err := f.svc.CollectReleasedBlobs(testCtx, f.work, "")
	if err == nil || next != digests[3] || !slices.Equal(left(), digests[:2]) {
		t.Fatal("one file kept the others", next, err, left())
	}
	if next, err = f.svc.CollectReleasedBlobs(testCtx, f.work, next); err != nil || next != "" {
		t.Fatal("no end", next, err)
	}
	if err = os.Chmod(broken, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = f.svc.CollectReleasedBlobs(testCtx, f.work, ""); err != nil || !slices.Equal(left(), digests[:1]) {
		t.Fatal("not collected on the next run", err, left())
	}
	if result, err := f.svc.CollectBlobGarbage(testCtx, f.work); err != nil || result.ScannedFiles != 1 || result.CollectedBlobs != 0 || !slices.Equal(left(), digests[:1]) {
		t.Fatal("a file on hold stopped the whole cleanup", result, err)
	}
	f.svc.BlobDirectory = ""
	if next, err = f.svc.CollectReleasedBlobs(testCtx, f.work, ""); err != nil || next != "" {
		t.Fatal("a server without files", next, err)
	}
}

// The shipped worker has rights in its own space only. The files of a space it cannot see stay, and the
// files of a deleted space go, but for one that another space still uses.
func TestPostgresFilesOfADeletedSpaceGo(t *testing.T) {
	_, owner, app := shippedRolesPostgres(t)
	auth, err := NewPostgresAuthorizer(app)
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	f.svc.Repo, f.svc.Auth, f.svc.BlobDirectory = app, auth, blobTestDir(t)
	human, worker := testPrincipalToken("files-owner"), testPrincipalToken("files-worker")
	grant := func(principal, role, token, project string) {
		t.Helper()
		actions := []string{"*"}
		if role == roleHuman {
			actions = append(actions, "as_user:*")
		}
		if err := owner.ProvisionPrincipal(testCtx, PrincipalGrant{PrincipalID: principal, Role: role, Token: token, OrganizationID: "default", ProjectID: project, Actions: actions}); err != nil {
			t.Fatal(err)
		}
	}
	grant("worker", roleService, worker, "default")
	ctx, work := ContextWithPostgresToken(testCtx, human), ContextWithPostgresToken(testCtx, worker)
	upload := func(project, text string) FileIngestResult {
		t.Helper()
		out, err := f.svc.IngestFile(ctx, human, FileIngestInput{Source: sourceInput(CreateInput{Scope: Scope{WorkspaceID: "default", ProjectID: project}}), Artifact: FileArtifactSpec{Kind: "code", MIME: "text/plain"}}, []byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	for _, project := range []string{"default", "hidden", "trash"} {
		grant("owner", roleHuman, human, project)
	}
	kept := map[string]FileIngestResult{}
	for _, file := range [][2]string{{"default", "first"}, {"hidden", "second"}, {"hidden", "shared"}} {
		kept[file[1]] = upload(file[0], file[1])
	}
	upload("trash", "shared")
	upload("trash", "third")
	files := func() (n int) {
		entries, err := os.ReadDir(f.svc.BlobDirectory)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if sourceHashPattern.MatchString(entry.Name()) {
				n++
			}
		}
		return n
	}
	if result, err := f.svc.CollectBlobGarbage(work, worker); err != nil || result.ReferencedFiles != 4 || result.CollectedBlobs != 0 || files() != 4 {
		t.Fatal("the cleanup command stops at a file of a space the worker cannot see", result, err, files())
	}
	if _, err = f.svc.DeleteSpace(ctx, human, Scope{WorkspaceID: "default", ProjectID: "trash"}, "trash"); err != nil {
		t.Fatal(err)
	}
	for after, more := "", true; more; more = after != "" {
		if after, err = f.svc.CollectReleasedBlobs(work, worker, after); err != nil {
			t.Fatal(err)
		}
	}
	if files() != 3 {
		t.Fatal("files after the space was deleted:", files())
	}
	for text, out := range kept {
		if got, err := f.svc.ReadArtifact(ctx, human, out.Source.Scope, out.Source.ID, out.Artifact.ID); err != nil || string(got) != text {
			t.Errorf("%s: %q %v", text, got, err)
		}
	}
}
