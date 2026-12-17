package memory

// The Gmail connector reads only the messages that match the owner's Gmail
// search query and/or carry every one of the owner's labels; it never reads
// the whole mailbox, so a query or a label is required. The first run lists
// the matching messages; later runs list matches received since the last run
// (after:<seconds>) and read the mailbox history (users.history.list) for
// deleted messages and removed labels. Gmail API v1: users.getProfile,
// users.labels.list, users.messages.list, users.messages.get, users.history.list.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const gmailPageSize = 25

func init() {
	oauth := googleOAuth
	oauth.Scopes = []string{"https://www.googleapis.com/auth/gmail.readonly"}
	registerConnector(&connectorProvider{name: "gmail", description: "Gmail: messages matching a query or labels", oauth: oauth,
		api: "https://gmail.googleapis.com", gap: 100 * time.Millisecond, list: gmailList, account: gmailAccount, validConfig: validGmailConfig})
}

// validGmailConfig: a query or labels is required, so the whole mailbox is never read.
func validGmailConfig(c ConnectorConfig) bool {
	return (strings.TrimSpace(c.Query) != "" || len(c.Labels) > 0) && len(c.Folders) == 0
}

// gmailCursor: Start and Since hold the mailbox history id and the time the
// first listing began; once it ends, History and After are where the next run
// reads from. Page is the listing's page token, HPage the history's.
type gmailCursor struct {
	Start   string `json:"start,omitempty"`
	Since   int64  `json:"since,omitempty"`
	Page    string `json:"page,omitempty"`
	History string `json:"history,omitempty"`
	After   int64  `json:"after,omitempty"`
	Deletes bool   `json:"deletes,omitempty"`
	HPage   string `json:"hpage,omitempty"`
}

func gmailAccount(ctx context.Context, c *connectorCall, _ connectorGrant) string {
	var p struct {
		EmailAddress string `json:"emailAddress"`
	}
	if c.getJSON(ctx, "/gmail/v1/users/me/profile", nil, &p) != nil {
		return ""
	}
	return p.EmailAddress
}

func gmailList(ctx context.Context, c *connectorCall, cfg ConnectorConfig, raw string) (connectorPage, error) {
	if !validGmailConfig(cfg) {
		return connectorPage{}, ErrInvalid // not set up yet: never read the whole mailbox
	}
	var cur gmailCursor
	if raw != "" && json.Unmarshal([]byte(raw), &cur) != nil {
		cur = gmailCursor{}
	}
	labels, err := gmailLabelIDs(ctx, c, cfg.Labels)
	if err != nil {
		return connectorPage{}, err
	}
	if cur.Deletes {
		return gmailHistory(ctx, c, labels, cur)
	}
	if cur.History == "" && cur.Start == "" {
		var p struct {
			HistoryID string `json:"historyId"`
		}
		if err = c.getJSON(ctx, "/gmail/v1/users/me/profile", nil, &p); err != nil {
			return connectorPage{}, err
		}
		cur.Start, cur.Since = p.HistoryID, time.Now().Unix()
	}
	return gmailListing(ctx, c, cfg.Query, labels, cur)
}

type gmailLabel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// gmailLabelIDs resolves label names (or ids) to Gmail label ids; an unknown label is an error.
func gmailLabelIDs(ctx context.Context, c *connectorCall, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var res struct {
		Labels []gmailLabel `json:"labels"`
	}
	if err := c.getJSON(ctx, "/gmail/v1/users/me/labels", nil, &res); err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(names))
	for _, name := range names {
		i := slices.IndexFunc(res.Labels, func(l gmailLabel) bool { return l.ID == name || strings.EqualFold(l.Name, name) })
		if i < 0 {
			return nil, errConnectorProvider
		}
		ids = append(ids, res.Labels[i].ID)
	}
	return ids, nil
}

// gmailListing reads one page of matching messages: all of them on the first
// run, those received since the last run afterwards. The last page moves on
// to the history (later runs) or straight to the next run's position.
func gmailListing(ctx context.Context, c *connectorCall, query string, labels []string, cur gmailCursor) (connectorPage, error) {
	q := strings.TrimSpace(query)
	if cur.History != "" {
		q = strings.TrimSpace(q + " after:" + strconv.FormatInt(cur.After-60, 10)) // a minute of overlap; unchanged messages are skipped
	}
	params := url.Values{"maxResults": {strconv.Itoa(gmailPageSize)}, "labelIds": labels}
	if q != "" {
		params.Set("q", q)
	}
	if cur.Page != "" {
		params.Set("pageToken", cur.Page)
	}
	var res struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
		NextPageToken string `json:"nextPageToken"`
	}
	if err := c.getJSON(ctx, "/gmail/v1/users/me/messages", params, &res); err != nil {
		return connectorPage{}, err
	}
	page := connectorPage{}
	for _, m := range res.Messages {
		item, err := gmailMessage(ctx, c, m.ID)
		if errors.Is(err, ErrNotFound) {
			page.Removed = append(page.Removed, m.ID)
			continue
		}
		if err != nil {
			return connectorPage{}, err
		}
		page.Items = append(page.Items, item)
	}
	next := cur
	next.Page = res.NextPageToken
	switch {
	case res.NextPageToken != "":
	case cur.History == "":
		next = gmailCursor{History: cur.Start, After: cur.Since}
	default:
		next.Deletes = true
	}
	page.Cursor, page.More = gmailCursorText(next), next.Page != "" || next.Deletes
	return page, nil
}

func gmailCursorText(c gmailCursor) string {
	b, _ := json.Marshal(c)
	return string(b)
}

// gmailHistory reads one page of the mailbox history since the last run:
// deleted messages, and messages that lost one of the configured labels, are removed.
func gmailHistory(ctx context.Context, c *connectorCall, labels []string, cur gmailCursor) (connectorPage, error) {
	params := url.Values{"startHistoryId": {cur.History}, "historyTypes": {"messageDeleted", "labelRemoved"}, "maxResults": {"100"}}
	if cur.HPage != "" {
		params.Set("pageToken", cur.HPage)
	}
	var res struct {
		History []struct {
			MessagesDeleted []gmailHistoryMessage `json:"messagesDeleted"`
			LabelsRemoved   []gmailHistoryMessage `json:"labelsRemoved"`
		} `json:"history"`
		NextPageToken string `json:"nextPageToken"`
		HistoryID     string `json:"historyId"`
	}
	err := c.getJSON(ctx, "/gmail/v1/users/me/history", params, &res)
	if errors.Is(err, ErrNotFound) {
		// The history is too old to read: list the matches again from the start.
		return connectorPage{Cursor: gmailCursorText(gmailCursor{}), More: true}, nil
	}
	if err != nil {
		return connectorPage{}, err
	}
	page := connectorPage{}
	for _, h := range res.History {
		for _, m := range h.MessagesDeleted {
			page.Removed = append(page.Removed, m.Message.ID)
		}
		for _, m := range h.LabelsRemoved {
			if slices.ContainsFunc(m.LabelIDs, func(id string) bool { return slices.Contains(labels, id) }) {
				page.Removed = append(page.Removed, m.Message.ID)
			}
		}
	}
	next := gmailCursor{History: cur.History, After: cur.After, Deletes: true, HPage: res.NextPageToken}
	if res.NextPageToken == "" {
		next = gmailCursor{History: cmpOr(res.HistoryID, cur.History), After: time.Now().Unix()}
	}
	page.Cursor, page.More = gmailCursorText(next), res.NextPageToken != ""
	return page, nil
}

type gmailHistoryMessage struct {
	Message struct {
		ID string `json:"id"`
	} `json:"message"`
	LabelIDs []string `json:"labelIds"`
}

type gmailPart struct {
	MIMEType string `json:"mimeType"`
	Filename string `json:"filename"`
	Headers  []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"headers"`
	Body struct {
		Data string `json:"data"`
	} `json:"body"`
	Parts []gmailPart `json:"parts"`
}

// gmailMessage reads one message: subject as the title, sender and date, then
// the plain-text body (or the HTML body as text). Attachments are not read.
func gmailMessage(ctx context.Context, c *connectorCall, id string) (connectorItem, error) {
	var m struct {
		ID           string    `json:"id"`
		InternalDate string    `json:"internalDate"`
		Payload      gmailPart `json:"payload"`
	}
	if err := c.getJSON(ctx, "/gmail/v1/users/me/messages/"+url.PathEscape(id), url.Values{"format": {"full"}}, &m); err != nil {
		return connectorItem{}, err
	}
	body := gmailBody(m.Payload, "text/plain")
	if body == "" {
		if h := gmailBody(m.Payload, "text/html"); h != "" {
			body, _ = htmlText(h)
		}
	}
	var head strings.Builder
	for _, name := range []string{"From", "Date"} {
		if v := gmailHeader(m.Payload, name); v != "" {
			head.WriteString(name + ": " + v + "\n")
		}
	}
	ms, _ := strconv.ParseInt(m.InternalDate, 10, 64)
	return connectorItem{ID: id, Title: gmailHeader(m.Payload, "Subject"), Text: strings.TrimSpace(head.String() + "\n" + body), Modified: time.UnixMilli(ms).UTC()}, nil
}

func gmailHeader(p gmailPart, name string) string {
	for _, h := range p.Headers {
		if strings.EqualFold(h.Name, name) {
			return strings.TrimSpace(h.Value)
		}
	}
	return ""
}

// gmailBody is the first inline part of the type, depth first.
func gmailBody(p gmailPart, mime string) string {
	if p.Filename == "" && strings.EqualFold(p.MIMEType, mime) && p.Body.Data != "" {
		b, err := base64.URLEncoding.WithPadding(base64.NoPadding).DecodeString(strings.TrimRight(p.Body.Data, "="))
		if err == nil {
			return string(b)
		}
	}
	for _, part := range p.Parts {
		if text := gmailBody(part, mime); text != "" {
			return text
		}
	}
	return ""
}
