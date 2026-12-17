package memory

// The Google Drive connector reads Google Docs (exported as plain text) and
// plain-text and Markdown files the grant can see, optionally only those
// directly inside some folders. The first run lists the files; later runs read
// the Drive changes feed from its page token (Drive API v3: changes.getStartPageToken,
// changes.list, files.list, files.export, files.get alt=media).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	gdriveDocMIME  = "application/vnd.google-apps.document"
	gdrivePageSize = 50
	// gdriveFileMax is the largest text file read (the export limit of Google Docs is 10 MB).
	gdriveFileMax = 10 << 20
	gdriveFields  = "id,name,mimeType,modifiedTime,trashed,size,webViewLink,parents"
)

var googleOAuth = connectorOAuth{App: "google", AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token",
	RevokeURL: "https://oauth2.googleapis.com/revoke", AuthParams: map[string]string{"access_type": "offline", "prompt": "consent", "include_granted_scopes": "true"}}

var gdriveFolderID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func init() {
	oauth := googleOAuth
	oauth.Scopes = []string{"https://www.googleapis.com/auth/drive.readonly"}
	registerConnector(&connectorProvider{name: "gdrive", description: "Google Drive: Google Docs and text files", oauth: oauth,
		api: "https://www.googleapis.com", gap: 100 * time.Millisecond, list: gdriveList, account: gdriveAccount, validConfig: validGDriveConfig})
}

// validGDriveConfig: folders are Drive folder ids; a document store has no mail filters.
func validGDriveConfig(c ConnectorConfig) bool {
	return c.Query == "" && len(c.Labels) == 0 && !slices.ContainsFunc(c.Folders, func(id string) bool { return !gdriveFolderID.MatchString(id) })
}

// gdriveCursor is the stored position: Start and List while the first listing
// runs, then Changes (the changes feed page token).
type gdriveCursor struct {
	Start   string `json:"start,omitempty"`
	List    string `json:"list,omitempty"`
	Changes string `json:"changes,omitempty"`
}

type gdriveFile struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	MIMEType     string   `json:"mimeType"`
	ModifiedTime string   `json:"modifiedTime"`
	Trashed      bool     `json:"trashed"`
	Size         string   `json:"size"`
	WebViewLink  string   `json:"webViewLink"`
	Parents      []string `json:"parents"`
}

func gdriveAccount(ctx context.Context, c *connectorCall, _ connectorGrant) string {
	var about struct {
		User struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"user"`
	}
	if c.getJSON(ctx, "/drive/v3/about", url.Values{"fields": {"user(emailAddress)"}}, &about) != nil {
		return ""
	}
	return about.User.EmailAddress
}

func gdriveList(ctx context.Context, c *connectorCall, cfg ConnectorConfig, raw string) (connectorPage, error) {
	var cur gdriveCursor
	if raw != "" && json.Unmarshal([]byte(raw), &cur) != nil {
		cur = gdriveCursor{}
	}
	if cur.Changes != "" {
		return gdriveChanges(ctx, c, cfg, cur)
	}
	if cur.Start == "" {
		var start struct {
			StartPageToken string `json:"startPageToken"`
		}
		if err := c.getJSON(ctx, "/drive/v3/changes/startPageToken", url.Values{"supportsAllDrives": {"true"}}, &start); err != nil {
			return connectorPage{}, err
		}
		if start.StartPageToken == "" {
			return connectorPage{}, errConnectorProvider
		}
		cur.Start = start.StartPageToken
	}
	return gdriveListing(ctx, c, cfg, cur)
}

// gdriveQuery is the files.list query: supported, not trashed, and in the folders when some are set.
func gdriveQuery(cfg ConnectorConfig) string {
	q := "trashed=false and (mimeType='" + gdriveDocMIME + "' or mimeType='text/plain' or mimeType='text/markdown')"
	if len(cfg.Folders) > 0 {
		in := make([]string, len(cfg.Folders))
		for i, id := range cfg.Folders {
			in[i] = "'" + id + "' in parents"
		}
		q += " and (" + strings.Join(in, " or ") + ")"
	}
	return q
}

// gdriveListing reads one page of the first listing; the last page switches to the changes feed.
func gdriveListing(ctx context.Context, c *connectorCall, cfg ConnectorConfig, cur gdriveCursor) (connectorPage, error) {
	q := url.Values{"q": {gdriveQuery(cfg)}, "pageSize": {strconv.Itoa(gdrivePageSize)}, "fields": {"nextPageToken,files(" + gdriveFields + ")"},
		"supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"}, "spaces": {"drive"}}
	if cur.List != "" {
		q.Set("pageToken", cur.List)
	}
	var res struct {
		NextPageToken string       `json:"nextPageToken"`
		Files         []gdriveFile `json:"files"`
	}
	if err := c.getJSON(ctx, "/drive/v3/files", q, &res); err != nil {
		return connectorPage{}, err
	}
	page := connectorPage{}
	if err := gdriveRead(ctx, c, cfg, res.Files, &page); err != nil {
		return connectorPage{}, err
	}
	next := gdriveCursor{Start: cur.Start, List: res.NextPageToken}
	if res.NextPageToken == "" {
		next = gdriveCursor{Changes: cur.Start}
	}
	page.Cursor, page.More = gdriveCursorText(next), res.NextPageToken != ""
	return page, nil
}

func gdriveCursorText(c gdriveCursor) string {
	b, _ := json.Marshal(c)
	return string(b)
}

// gdriveChanges reads one page of the changes feed.
func gdriveChanges(ctx context.Context, c *connectorCall, cfg ConnectorConfig, cur gdriveCursor) (connectorPage, error) {
	q := url.Values{"pageToken": {cur.Changes}, "pageSize": {strconv.Itoa(gdrivePageSize)}, "includeRemoved": {"true"}, "spaces": {"drive"},
		"supportsAllDrives": {"true"}, "includeItemsFromAllDrives": {"true"},
		"fields": {"nextPageToken,newStartPageToken,changes(fileId,removed,file(" + gdriveFields + "))"}}
	var res struct {
		NextPageToken     string `json:"nextPageToken"`
		NewStartPageToken string `json:"newStartPageToken"`
		Changes           []struct {
			FileID  string      `json:"fileId"`
			Removed bool        `json:"removed"`
			File    *gdriveFile `json:"file"`
		} `json:"changes"`
	}
	if err := c.getJSON(ctx, "/drive/v3/changes", q, &res); err != nil {
		return connectorPage{}, err
	}
	page, files := connectorPage{}, []gdriveFile{}
	for _, ch := range res.Changes {
		if ch.Removed || ch.File == nil || ch.File.Trashed || !gdriveWanted(cfg, *ch.File) {
			page.Removed = append(page.Removed, ch.FileID) // gone, trashed, or out of the folders: unknown ids are ignored
			continue
		}
		files = append(files, *ch.File)
	}
	if err := gdriveRead(ctx, c, cfg, files, &page); err != nil {
		return connectorPage{}, err
	}
	next := cmpOr(res.NextPageToken, res.NewStartPageToken)
	if next == "" {
		return connectorPage{}, errConnectorProvider
	}
	page.Cursor, page.More = gdriveCursorText(gdriveCursor{Changes: next}), res.NextPageToken != ""
	return page, nil
}

// gdriveWanted: a supported type, and directly inside one of the folders when some are set.
func gdriveWanted(cfg ConnectorConfig, f gdriveFile) bool {
	if f.MIMEType != gdriveDocMIME && f.MIMEType != "text/plain" && f.MIMEType != "text/markdown" {
		return false
	}
	return len(cfg.Folders) == 0 || slices.ContainsFunc(f.Parents, func(p string) bool { return slices.Contains(cfg.Folders, p) })
}

// gdriveRead reads each file's text into the page. A file too large or not
// UTF-8 is left out; a file deleted meanwhile counts as removed.
func gdriveRead(ctx context.Context, c *connectorCall, cfg ConnectorConfig, files []gdriveFile, page *connectorPage) error {
	for _, f := range files {
		if !gdriveWanted(cfg, f) {
			continue
		}
		if n, err := strconv.ParseInt(f.Size, 10, 64); err == nil && n > gdriveFileMax {
			continue
		}
		text, err := gdriveText(ctx, c, f)
		if errors.Is(err, ErrNotFound) {
			page.Removed = append(page.Removed, f.ID)
			continue
		}
		if errors.Is(err, errBlobTooLarge) {
			continue
		}
		if err != nil {
			return err
		}
		modified, _ := time.Parse(time.RFC3339, f.ModifiedTime)
		page.Items = append(page.Items, connectorItem{ID: f.ID, Title: f.Name, URL: f.WebViewLink, Text: text, Modified: modified})
	}
	return nil
}

func gdriveText(ctx context.Context, c *connectorCall, f gdriveFile) (string, error) {
	path, q := "/drive/v3/files/"+url.PathEscape(f.ID), url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}
	if f.MIMEType == gdriveDocMIME {
		path, q = path+"/export", url.Values{"mimeType": {"text/plain"}}
	}
	raw, err := c.do(ctx, http.MethodGet, path, q, nil)
	if err != nil {
		return "", err
	}
	text := strings.TrimPrefix(string(raw), "\uFEFF")
	if !utf8.ValidString(text) {
		return "", errBlobTooLarge // not text the extractor can read; left out like an oversized file
	}
	return text, nil
}
