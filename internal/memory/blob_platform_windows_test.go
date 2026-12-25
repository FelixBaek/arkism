package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsBlobStorePrivateAndLocked(t *testing.T) {
	dir := t.TempDir()
	setWindowsBlobTestDACL(t, dir, "(A;OICI;FR;;;WD)")
	store := blobStore{dir: dir}
	if err := store.locked(t.Context(), func(*lockedBlobs) error { t.Fatal("public root accepted"); return nil }); !errors.Is(err, ErrInvalid) {
		t.Fatalf("public root: %v", err)
	}
	setWindowsBlobTestDACL(t, dir, "")
	body := "synthetic Windows attachment"
	digest := ContentHash(body)
	if err := store.locked(t.Context(), func(blob *lockedBlobs) error {
		ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
		defer cancel()
		if err := store.locked(ctx, func(*lockedBlobs) error { t.Fatal("duplicate lock"); return nil }); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("second lock: %v", err)
		}
		if _, _, err := blob.put(strings.NewReader(body), digest); err != nil {
			return err
		}
		return blob.verify(digest, digest, int64(len(body)))
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(dir, digest), filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := store.locked(t.Context(), func(blob *lockedBlobs) error {
		if err := blob.verify(digest, digest, int64(len(body))); !errors.Is(err, ErrInvalid) {
			t.Fatalf("hard-linked file: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func blobTestDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	setWindowsBlobTestDACL(t, dir, "")
	return dir
}

// blobChmod gives a blob path the ACL that stands for mode: the owner alone for 0600 and 0700,
// readable by everyone for any other mode.
func blobChmod(t *testing.T, path string, mode os.FileMode) error {
	t.Helper()
	extra := ""
	if mode != 0600 && mode != 0700 {
		extra = "(A;OICI;FR;;;WD)"
	}
	setWindowsBlobTestDACL(t, path, extra)
	return nil
}

// blobSymlink skips the case when this account may not create symbolic links
// (Windows allows it to administrators and in Developer Mode).
func blobSymlink(t *testing.T, target, link string) error {
	t.Helper()
	err := os.Symlink(target, link)
	if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		t.Skip("this account may not create symbolic links")
	}
	return err
}

func setWindowsBlobTestDACL(t *testing.T, dir, extra string) {
	t.Helper()
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")" + extra)
	if err != nil {
		t.Fatal(err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsAttachmentPostgresRoundTrip(t *testing.T) {
	bin := os.Getenv("POSTGRES_TEST_PG_BINDIR")
	if bin == "" {
		t.Skip("requires native PostgreSQL dump and restore executables")
	}
	// "manifest" restores the files with a written manifest, as a backup bundle
	// does; "copied directory" copies the old file directory with its binding
	// marker and lets -restored-dump write the manifest.
	t.Run("manifest", func(t *testing.T) { windowsAttachmentRoundTrip(t, bin, false) })
	t.Run("copied directory", func(t *testing.T) { windowsAttachmentRoundTrip(t, bin, true) })
}

// windowsRoundTrip is one original server with an uploaded attachment, its
// dump loaded into a second database, and the clone's empty file directory.
type windowsRoundTrip struct {
	ctx                    context.Context
	scope                  Scope
	owner, worker          string
	source, restored       *Postgres
	originDir, restoredDir string
	svc                    *Service
	item                   FileIngestResult
	body                   []byte
	dump                   string
}

func windowsAttachmentRoundTrip(t *testing.T, bin string, copied bool) {
	r := newWindowsRoundTrip(t)
	r.upload(t)
	r.dumpAndRestore(t, bin)
	clone := r.newService(t, r.restored, r.restoredDir)
	blob := filepath.Join(r.restoredDir, r.item.Artifact.Digest)
	if err := os.WriteFile(blob, r.body, 0600); err != nil {
		t.Fatal(err)
	}
	binding, err := os.ReadFile(filepath.Join(r.originDir, ".database"))
	if err != nil {
		t.Fatal(err)
	}
	if copied {
		r.prepareCopiedDirectory(t, clone, binding)
	} else {
		r.writeManifest(t, binding)
	}
	if !errors.Is(clone.CheckBlobStorage(r.ctx), ErrUnavailable) {
		t.Fatal("unadopted files were available")
	}
	if err = clone.AdoptRestoredBlobs(ContextWithPostgresToken(r.ctx, r.worker), r.worker); err != nil {
		t.Fatal(err)
	}
	if err = clone.CheckBlobStorage(r.ctx); err != nil {
		t.Fatal(err)
	}
	if rebound, err := os.ReadFile(filepath.Join(r.restoredDir, ".database")); err != nil || string(rebound) == string(binding) {
		t.Fatal("restored directory still bound to the original database", err)
	}
	r.releaseReview(t)
	if actual, err := clone.ReadArtifact(r.ctx, r.owner, r.scope, r.item.Source.ID, r.item.Artifact.ID); err != nil || !bytes.Equal(actual, r.body) {
		t.Fatalf("restored attachment: %v", err)
	}
	r.eraseOriginal(t, blob)
}

func newWindowsRoundTrip(t *testing.T) *windowsRoundTrip {
	r := &windowsRoundTrip{ctx: t.Context(), scope: Scope{WorkspaceID: "windows-test", ProjectID: "attachments", UserID: "owner"},
		body: []byte("synthetic FelixPC attachment")}
	r.source, r.restored = isolatedPostgres(t), isolatedPostgresSchema(t, false)
	r.originDir, r.restoredDir = t.TempDir(), t.TempDir()
	setWindowsBlobTestDACL(t, r.originDir, "")
	setWindowsBlobTestDACL(t, r.restoredDir, "")
	var err error
	if r.owner, err = NewPrincipalToken(); err != nil {
		t.Fatal(err)
	}
	if r.worker, err = NewPrincipalToken(); err != nil {
		t.Fatal(err)
	}
	for _, grant := range []PrincipalGrant{
		{PrincipalID: "owner", Role: roleHuman, Token: r.owner, OrganizationID: r.scope.WorkspaceID, ProjectID: r.scope.ProjectID, Actions: []string{"*"}},
		{PrincipalID: "worker", Role: roleService, Token: r.worker, OrganizationID: r.scope.WorkspaceID, ProjectID: r.scope.ProjectID, Actions: []string{"*"}},
		{PrincipalID: "worker", Role: roleService, Token: r.worker, OrganizationID: blobScope().WorkspaceID, ProjectID: blobScope().ProjectID, Actions: []string{"*"}},
	} {
		if err := r.source.ProvisionPrincipal(r.ctx, grant); err != nil {
			t.Fatal(err)
		}
	}
	r.svc = r.newService(t, r.source, r.originDir)
	return r
}

func (r *windowsRoundTrip) newService(t *testing.T, repo *Postgres, dir string) *Service {
	auth, err := NewPostgresAuthorizer(repo)
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Repo: repo, Auth: auth, BlobDirectory: dir}
}

func (r *windowsRoundTrip) upload(t *testing.T) {
	now := time.Now().UTC()
	in := FileIngestInput{
		Source: CreateInput{Scope: r.scope, Kind: "document", OriginProduct: "brain", SourceRef: "fixture/windows-attachment",
			CollectedAt: &now, Sensitivity: "internal", IdempotencyKey: "synthetic-file"},
		Artifact: FileArtifactSpec{Kind: "tool_output", MIME: "text/plain"},
	}
	var upload bytes.Buffer
	form := multipart.NewWriter(&upload)
	metadata, err := form.CreateFormField("metadata")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(metadata).Encode(in); err != nil {
		t.Fatal(err)
	}
	content, err := form.CreatePart(textproto.MIMEHeader{"Content-Disposition": {`form-data; name="file"; filename="fixture.txt"`}, "Content-Type": {"text/plain"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = content.Write(r.body); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/sources/ingest", &upload)
	req.Header.Set("Authorization", "Bearer "+r.owner)
	req.Header.Set("Content-Type", form.FormDataContentType())
	out := httptest.NewRecorder()
	Handler(r.svc).ServeHTTP(out, req)
	if out.Code != http.StatusCreated || json.Unmarshal(out.Body.Bytes(), &r.item) != nil || r.item.Artifact.Digest != ContentHash(string(r.body)) {
		t.Fatalf("upload: %d %s", out.Code, out.Body)
	}
	if out = r.readHTTP(r.svc); out.Code != http.StatusOK || !bytes.Equal(out.Body.Bytes(), r.body) {
		t.Fatalf("original download: %d", out.Code)
	}
}

func (r *windowsRoundTrip) readHTTP(s *Service) *httptest.ResponseRecorder {
	path := "/v1/sources/" + r.item.Source.ID + "/artifacts/" + r.item.Artifact.ID +
		"?workspace_id=windows-test&project_id=attachments&user_id=owner"
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+r.owner)
	out := httptest.NewRecorder()
	Handler(s).ServeHTTP(out, req)
	return out
}

func (r *windowsRoundTrip) dumpAndRestore(t *testing.T, bin string) {
	r.dump = filepath.Join(t.TempDir(), "database.pgdump")
	runPG := func(repo *Postgres, program string, args ...string) {
		t.Helper()
		cfg := repo.pool.Config().ConnConfig
		cmd := exec.CommandContext(r.ctx, filepath.Join(bin, program+".exe"),
			append([]string{"-h", cfg.Host, "-p", strconv.Itoa(int(cfg.Port)), "-U", cfg.User, "-d", cfg.Database}, args...)...)
		cmd.Env = append(os.Environ(), "PGPASSWORD="+cfg.Password)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", program, err, output)
		}
	}
	runPG(r.source, "pg_dump", "-Fc", "-f", r.dump)
	runPG(r.restored, "pg_restore", "--exit-on-error", r.dump)
}

// writeManifest writes the manifest by hand, as a backup bundle's extract does.
func (r *windowsRoundTrip) writeManifest(t *testing.T, binding []byte) {
	ids := strings.Split(strings.TrimSpace(string(binding)), "\n")
	if len(ids) != 2 {
		t.Fatal("invalid original binding")
	}
	database, err := os.ReadFile(r.dump)
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := json.Marshal(blobBackupManifest{
		Version: 1, SourceIdentity: ids[0], SourceRootID: ids[1],
		Database: backupFile{Digest: ContentHash(string(database)), Bytes: int64(len(database))},
		Files:    []backupFile{{Digest: r.item.Artifact.Digest, Bytes: int64(len(r.body))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(r.restoredDir, ".restore-pending"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
}

// prepareCopiedDirectory copies the original binding marker with the files and
// lets PrepareRestoredBlobs write the manifest.
func (r *windowsRoundTrip) prepareCopiedDirectory(t *testing.T, clone *Service, binding []byte) {
	if err := os.WriteFile(filepath.Join(r.restoredDir, ".database"), binding, 0600); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(clone.CheckBlobStorage(r.ctx), ErrBlobStoreOtherDatabase) {
		t.Fatal("copied directory not reported as another database's")
	}
	workerCtx := ContextWithPostgresToken(r.ctx, r.worker)
	// The original database's own directory is not a restore.
	if !errors.Is(r.svc.PrepareRestoredBlobs(workerCtx, r.worker, r.dump), ErrDenied) {
		t.Fatal("live directory prepared as a restore")
	}
	if err := clone.PrepareRestoredBlobs(workerCtx, r.worker, r.dump); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(clone.CheckBlobStorage(r.ctx), ErrRestoredBlobsPending) {
		t.Fatal("prepared files were available before adoption")
	}
}

func (r *windowsRoundTrip) releaseReview(t *testing.T) {
	if !errors.Is(r.restored.CheckRestorePublication(r.ctx), ErrRestoreReviewPending) {
		t.Fatal("blob adoption skipped the restore review")
	}
	if !errors.Is(r.restored.ReleaseRestoreReview(ContextWithPostgresToken(r.ctx, r.worker)), ErrDenied) {
		t.Fatal("a token-bound caller released the review")
	}
	if err := r.restored.ReleaseRestoreReview(r.ctx); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(r.restored.ReleaseRestoreReview(r.ctx), ErrNotFound) {
		t.Fatal("released review reported again")
	}
	if err := r.restored.CheckRestorePublication(r.ctx); err != nil && !errors.Is(err, ErrNativeRestoreReviewPending) {
		t.Fatal("review released but publication still blocked", err)
	}
}

// eraseOriginal erases the original through the privacy workflow. The clone remains isolated.
func (r *windowsRoundTrip) eraseOriginal(t *testing.T, cloneBlob string) {
	if _, err := r.svc.RequestPrivacyDeletion(r.ctx, r.owner, PrivacyDeletionRequest{
		Scope: r.scope, IdempotencyKey: "synthetic-delete", TargetType: "source_event", TargetIDs: []string{r.item.Source.ID}, Reason: "owner_request",
	}); err != nil {
		t.Fatal(err)
	}
	if out := r.readHTTP(r.svc); out.Code != http.StatusNotFound && out.Code != http.StatusForbidden {
		t.Fatalf("attachment visible during deletion: %d", out.Code)
	}
	workerCtx := ContextWithPostgresToken(r.ctx, r.worker)
	if _, err := r.svc.RunPrivacyRuntimeStep(workerCtx, r.worker); err != nil {
		t.Fatal(err)
	}
	originalBlob := filepath.Join(r.originDir, r.item.Artifact.Digest)
	for tick := range 64 {
		if err := r.svc.WorkOnce(workerCtx, r.worker); err != nil && !errors.Is(err, ErrNotFound) {
			t.Fatalf("worker iteration %d: %v", tick, err)
		}
		if _, err := os.Stat(originalBlob); errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	if _, err := os.Stat(originalBlob); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("worker did not remove the source blob: %v", err)
	}
	if _, err := os.Stat(cloneBlob); err != nil {
		t.Fatalf("deletion touched the isolated clone: %v", err)
	}
}
