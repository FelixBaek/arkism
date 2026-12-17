package memory

import (
	"html/template"
	"net/http"
	"net/url"
)

// The consent page. It is never framed (frame-ancestors 'none'), loads no
// script or remote resource, is never cached, and sends no referrer, so the
// code in the redirect and the token typed into it reach no third party.

type consentView struct {
	Problem    string
	ClientName string
	ClientID   string
	Redirect   string
	Host       string
	Loopback   bool
	Write      bool // the client asked for read-write
	Request    string
	Workspace  string
	Project    string
}

func newConsentView(c OAuthClient, req oauthRequest, signed, workspace, project string) consentView {
	host := req.RedirectURI
	if u, err := url.Parse(req.RedirectURI); err == nil {
		host = u.Host
	}
	if workspace == "" || !scopeName(workspace) {
		workspace = "default"
	}
	if project == "" || !scopeName(project) {
		project = "default"
	}
	return consentView{ClientName: c.Name, ClientID: c.ID, Redirect: req.RedirectURI, Host: host, Loopback: loopbackRedirectHost(req.RedirectURI),
		Write: req.Access == "write", Request: signed, Workspace: workspace, Project: project}
}

var consentTemplate = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer"><title>Arkism: connect an assistant</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;max-width:34rem;margin:2rem auto;padding:0 1rem;color:#1d1d1f}
h1{font-size:1.3rem}.box{border:1px solid #d0d0d5;border-radius:8px;padding:1rem;margin:1rem 0}
.warn{background:#fff4e5;border-color:#f0b35a}.err{background:#fdecea;border-color:#e0928a}
label{display:block;margin:.6rem 0 .2rem;font-weight:600}input[type=text],input[type=password]{width:100%;padding:.45rem;box-sizing:border-box}
.choice{font-weight:400}button{padding:.5rem 1rem;margin:.8rem .5rem 0 0;font-size:1rem}code{word-break:break-all}
</style></head><body>
<h1>Connect an assistant to Arkism</h1>
{{if .Problem}}<div class="box err">{{.Problem}}</div>
{{else}}
<div class="box"><p><strong>{{.ClientName}}</strong> wants to use your Arkism memory through MCP.</p>
<p>After you approve, Arkism sends you back to <strong>{{.Host}}</strong>:<br><code>{{.Redirect}}</code></p>
<p>Requested: {{if .Write}}read and propose (arkism:read arkism:write){{else}}read only (arkism:read){{end}}</p></div>
{{if .Loopback}}<div class="box warn">This client receives the approval on this computer (a local address). Approve only if you started the connection yourself, here.</div>{{end}}
<form method="post" action="/oauth/authorize" autocomplete="off">
<input type="hidden" name="request" value="{{.Request}}">
<label for="owner_token">Owner token</label>
<input type="password" id="owner_token" name="owner_token" required>
<label for="workspace_id">Workspace</label><input type="text" id="workspace_id" name="workspace_id" value="{{.Workspace}}" required>
<label for="project_id">Space</label><input type="text" id="project_id" name="project_id" value="{{.Project}}" required>
<label>Access</label>
<label class="choice"><input type="radio" name="access" value="read" checked> Read only: recall, search, skills and wiki</label>
{{if .Write}}<label class="choice"><input type="radio" name="access" value="write"> Read and propose: also save memory candidates, work notes and documents for your review</label>{{end}}
<p>The assistant gets its own short-lived key for this one space, never your owner token. You can revoke it at any time.</p>
<button type="submit" name="decision" value="approve">Approve</button>
<button type="submit" name="decision" value="deny" formnovalidate>Deny</button>
</form>
{{end}}
</body></html>
`))

func oauthPage(w http.ResponseWriter, status int, v consentView) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = consentTemplate.Execute(w, v)
}
