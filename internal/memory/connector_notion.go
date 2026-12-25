package memory

// The Notion connector reads the pages a Notion workspace shared with the
// integration. Notion has no change feed, so a run searches pages newest edit
// first and stops where the previous complete scan had seen everything. Each
// page is then read as Markdown (GET /v1/pages/{id}/markdown), or from its blocks
// when that is refused. A page in the trash, or one that is gone, is removed.

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
)

const (
	notionVersion    = "2026-12-01"
	notionPageSize   = 100
	notionBlockDepth = 3
	notionBlocksMax  = 2000
	// notionRecent: pages edited this shortly before a scan are read again by the next one. Edit
	// times are whole minutes, so a page may change again without a newer time, and the search
	// shows an edit with some delay.
	notionRecent = 10 * time.Minute
)

func init() {
	registerConnector(&connectorProvider{name: "notion", description: "Notion: pages shared with the integration",
		oauth: connectorOAuth{App: "notion", AuthURL: "https://api.notion.com/v1/oauth/authorize", TokenURL: "https://api.notion.com/v1/oauth/token",
			BasicJSON: true, AuthParams: map[string]string{"owner": "user"}},
		api: "https://api.notion.com", headers: map[string]string{"Notion-Version": notionVersion}, gap: 350 * time.Millisecond,
		list: notionList, read: notionText, account: notionAccount, validConfig: func(c ConnectorConfig) bool { return c.Query == "" && len(c.Labels) == 0 && len(c.Folders) == 0 }})
}

func notionAccount(_ context.Context, _ *connectorCall, g connectorGrant) string {
	return g.Extra["workspace_name"]
}

// notionCursor: a scan reads the pages edited after Since. Top is the newest edit
// of the scan in progress, At when it began and Next its search cursor.
type notionCursor struct {
	Since string `json:"since,omitempty"`
	Top   string `json:"top,omitempty"`
	At    string `json:"at,omitempty"`
	Next  string `json:"next,omitempty"`
}

// after is the Since of the next scan: the newest edit this one saw, or notionRecent before it began
// when pages were edited later than that.
func (c notionCursor) after() string {
	at, _ := time.Parse(time.RFC3339, c.At)
	if recent := at.Add(-notionRecent).Format(time.RFC3339); notionTime(c.Top) > notionTime(recent) {
		return recent
	}
	return cmpOr(c.Top, c.Since)
}

type notionPage struct {
	Object         string                     `json:"object"`
	ID             string                     `json:"id"`
	LastEditedTime string                     `json:"last_edited_time"`
	InTrash        bool                       `json:"in_trash"`
	Archived       bool                       `json:"archived"`
	URL            string                     `json:"url"`
	Properties     map[string]json.RawMessage `json:"properties"`
}

func notionList(ctx context.Context, c *connectorCall, _ ConnectorConfig, raw string) (connectorPage, error) {
	var cur notionCursor
	if raw != "" && json.Unmarshal([]byte(raw), &cur) != nil {
		cur = notionCursor{}
	}
	body := map[string]any{"filter": map[string]string{"property": "object", "value": "page"}, "page_size": notionPageSize,
		"sort": map[string]string{"timestamp": "last_edited_time", "direction": "descending"}}
	if cur.Next != "" {
		body["start_cursor"] = cur.Next
	} else {
		cur.At = time.Now().UTC().Format(time.RFC3339)
	}
	var res struct {
		Results    []notionPage `json:"results"`
		HasMore    bool         `json:"has_more"`
		NextCursor string       `json:"next_cursor"`
	}
	if err := c.postJSON(ctx, "/v1/search", body, &res); err != nil {
		return connectorPage{}, err
	}
	page, done := notionRefs(&cur, res.Results)
	next := notionCursor{Since: cur.Since, Top: cur.Top, At: cur.At, Next: res.NextCursor}
	if done || !res.HasMore || res.NextCursor == "" {
		next = notionCursor{Since: cur.after()}
	}
	b, _ := json.Marshal(next)
	page.Cursor, page.More = string(b), next.Next != ""
	return page, nil
}

// notionRefs names the pages edited after the last scan; done says the scan reached it.
func notionRefs(cur *notionCursor, results []notionPage) (connectorPage, bool) {
	page := connectorPage{}
	for _, p := range results {
		if p.Object != "page" || p.ID == "" {
			continue
		}
		if cur.Since != "" && notionTime(p.LastEditedTime) <= notionTime(cur.Since) {
			return page, true
		}
		if notionTime(p.LastEditedTime) > notionTime(cur.Top) {
			cur.Top = p.LastEditedTime
		}
		if p.InTrash || p.Archived {
			page.Removed = append(page.Removed, p.ID)
			continue
		}
		modified, _ := time.Parse(time.RFC3339, p.LastEditedTime)
		page.Items = append(page.Items, ConnectorRef{ID: p.ID, Title: notionTitle(p), URL: p.URL, Modified: modified})
	}
	return page, false
}

// notionTime orders edit times; an unreadable time sorts first.
func notionTime(v string) string {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return ""
	}
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

// notionTitle is the plain text of the page's title property.
func notionTitle(p notionPage) string {
	for _, raw := range p.Properties {
		var prop struct {
			Type  string           `json:"type"`
			Title []notionRichText `json:"title"`
		}
		if json.Unmarshal(raw, &prop) == nil && prop.Type == "title" {
			return notionPlain(prop.Title)
		}
	}
	return ""
}

type notionRichText struct {
	PlainText string `json:"plain_text"`
}

func notionPlain(rt []notionRichText) string {
	var b strings.Builder
	for _, t := range rt {
		b.WriteString(t.PlainText)
	}
	return b.String()
}

// notionText reads a page as Markdown, or from its blocks when the Markdown route is refused.
func notionText(ctx context.Context, c *connectorCall, ref *ConnectorRef) (string, error) {
	var md struct {
		Markdown string `json:"markdown"`
	}
	err := c.getJSON(ctx, "/v1/pages/"+url.PathEscape(ref.ID)+"/markdown", url.Values{"markdown_version": {"v2"}}, &md)
	if err == nil {
		return md.Markdown, nil
	}
	if !errors.Is(err, errConnectorProvider) {
		return "", err
	}
	var b strings.Builder
	n := 0
	if err = notionBlocks(ctx, c, ref.ID, 0, &b, &n); err != nil {
		return "", err
	}
	return b.String(), nil
}

// notionBlocks writes the text of a block's children, depth first, bounded in depth and count.
func notionBlocks(ctx context.Context, c *connectorCall, id string, depth int, b *strings.Builder, n *int) error {
	for cursor := ""; ; {
		q := url.Values{"page_size": {"100"}}
		if cursor != "" {
			q.Set("start_cursor", cursor)
		}
		var res struct {
			Results    []map[string]json.RawMessage `json:"results"`
			HasMore    bool                         `json:"has_more"`
			NextCursor string                       `json:"next_cursor"`
		}
		if err := c.getJSON(ctx, "/v1/blocks/"+url.PathEscape(id)+"/children", q, &res); err != nil {
			return err
		}
		for _, raw := range res.Results {
			if *n++; *n > notionBlocksMax {
				return nil
			}
			if err := notionBlock1(ctx, c, raw, depth, b, n); err != nil {
				return err
			}
		}
		if !res.HasMore || res.NextCursor == "" {
			return nil
		}
		cursor = res.NextCursor
	}
}

func notionBlock1(ctx context.Context, c *connectorCall, raw map[string]json.RawMessage, depth int, b *strings.Builder, n *int) error {
	var head struct {
		ID          string `json:"id"`
		Type        string `json:"type"`
		HasChildren bool   `json:"has_children"`
	}
	_ = json.Unmarshal(mustRaw(raw), &head)
	var body struct {
		RichText []notionRichText `json:"rich_text"`
	}
	if json.Unmarshal(raw[head.Type], &body) == nil {
		if line := notionPlain(body.RichText); line != "" {
			b.WriteString(strings.Repeat("  ", depth) + line + "\n")
		}
	}
	if head.HasChildren && depth+1 < notionBlockDepth && head.Type != "child_page" && head.Type != "child_database" {
		return notionBlocks(ctx, c, head.ID, depth+1, b, n)
	}
	return nil
}

func mustRaw(m map[string]json.RawMessage) []byte {
	b, _ := json.Marshal(m)
	return b
}
