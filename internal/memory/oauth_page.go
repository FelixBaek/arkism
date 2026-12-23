package memory

import (
	"html/template"
	"net/http"
	"net/url"

	"github.com/FelixBaek/arkism/internal/langnote"
)

// The consent page, in Korean or English by the browser's language. It is never framed
// (frame-ancestors 'none'), loads no script or remote resource, is never cached, and sends no
// referrer, so the code in the redirect and the token typed into it reach no third party.

type consentView struct {
	Text       consentText
	Problem    string
	ClientName string
	Redirect   string
	Host       string
	Loopback   bool
	Write      bool   // the client asked for read-write
	Access     string // the choice shown as picked
	Request    string // the signed request; without it the page has no form
	Workspace  string
	Project    string
}

func newConsentView(t consentText, c OAuthClient, req oauthRequest, signed string) consentView {
	host := req.RedirectURI
	if u, err := url.Parse(req.RedirectURI); err == nil {
		host = u.Host
	}
	return consentView{Text: t, ClientName: c.Name, Redirect: req.RedirectURI, Host: host, Loopback: loopbackRedirectHost(req.RedirectURI),
		Write: req.Access == "write", Request: signed}
}

// consentText is the page in one language.
type consentText struct {
	Lang, Title, Wants, SendsBack, Requested, RequestedRead, RequestedWrite, Loopback string
	Token, Workspace, Project, Access, Read, Write, Note, Approve, Deny               string

	// problems
	UnknownClient, BadRedirect, NotStarted, Unreadable, Expired, TooMany, Missing, BadScope, Refused, NotRecorded string
}

var consentEnglish = consentText{
	Lang: "en", Title: "Connect an assistant to Arkism",
	Wants:     "wants to use your Arkism memory through MCP.",
	SendsBack: "After you approve, Arkism sends you back to this address:",
	Requested: "Requested:", RequestedRead: "read only (arkism:read)", RequestedWrite: "read and propose (arkism:read arkism:write)",
	Loopback: "This client receives the approval on this computer (a local address). Approve only if you started the connection yourself, here.",
	Token:    "Owner token", Workspace: "Workspace", Project: "Space", Access: "Access",
	Read:    "Read only: recall, search, skills and wiki",
	Write:   "Read and propose: also save memory candidates, work notes and documents for your review",
	Note:    "The assistant gets its own short-lived key for this one space, never your owner token. You can revoke it at any time.",
	Approve: "Approve", Deny: "Deny",

	UnknownClient: "Arkism does not know this client. Remove the connector from the assistant and add it again.",
	BadRedirect:   "The return address is not one this client registered. Remove the connector from the assistant and add it again.",
	NotStarted:    "The server could not start the sign-in. Try again.",
	Unreadable:    "The form could not be read. Start the connection again from the assistant.",
	Expired:       "This approval page expired or was opened elsewhere. Start the connection again from the assistant.",
	TooMany:       "Too many attempts. Wait a few seconds and try again.",
	Missing:       "Enter the owner token.",
	BadScope:      "The workspace or space name is not valid.",
	Refused:       "The token was not accepted. It must be the owner token, with access to this workspace and space.",
	NotRecorded:   "The server could not record the approval. Try again.",
}

var consentKorean = consentText{
	Lang: "ko", Title: "어시스턴트를 Arkism에 연결",
	Wants:     "앱이 MCP로 내 Arkism 기억을 쓰려고 해요.",
	SendsBack: "승인하면 이 주소로 돌아가요:",
	Requested: "요청한 권한:", RequestedRead: "읽기만 (arkism:read)", RequestedWrite: "읽기와 제안 (arkism:read arkism:write)",
	Loopback: "이 앱은 이 컴퓨터의 로컬 주소로 승인 결과를 받아요. 지금 이 컴퓨터에서 직접 연결을 시작했을 때만 승인하세요.",
	Token:    "주인 토큰", Workspace: "작업 공간", Project: "공간", Access: "권한",
	Read:    "읽기만: 기억 찾기, 검색, 스킬, 위키",
	Write:   "읽기와 제안: 내가 검토할 기억 후보, 작업 기록, 문서도 저장",
	Note:    "어시스턴트는 주인 토큰을 받지 않고, 이 공간에서만 쓰는 짧은 열쇠를 따로 받아요. 언제든 끊을 수 있어요.",
	Approve: "승인", Deny: "거절",

	UnknownClient: "모르는 앱이에요. 어시스턴트에서 커넥터를 지우고 다시 추가해 주세요.",
	BadRedirect:   "이 앱이 등록한 주소가 아니에요. 어시스턴트에서 커넥터를 지우고 다시 추가해 주세요.",
	NotStarted:    "로그인을 시작하지 못했어요. 다시 시도해 주세요.",
	Unreadable:    "입력한 내용을 읽지 못했어요. 어시스턴트에서 다시 연결해 주세요.",
	Expired:       "승인 화면이 만료됐거나 다른 곳에서 열렸어요. 어시스턴트에서 다시 연결해 주세요.",
	TooMany:       "시도가 너무 많아요. 몇 초 뒤에 다시 시도해 주세요.",
	Missing:       "주인 토큰을 입력해 주세요.",
	BadScope:      "작업 공간이나 공간 이름이 올바르지 않아요.",
	Refused:       "토큰을 받아들이지 못했어요. 이 작업 공간과 공간을 쓸 수 있는 주인 토큰이어야 해요.",
	NotRecorded:   "승인을 저장하지 못했어요. 다시 시도해 주세요.",
}

// consentLanguage picks the page's language from the browser's.
func consentLanguage(r *http.Request) consentText {
	if langnote.Pick("", r.Header.Get("Accept-Language"), "") == consentKorean.Lang {
		return consentKorean
	}
	return consentEnglish
}

var consentTemplate = template.Must(template.New("consent").Parse(`<!doctype html>
<html lang="{{.Text.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer"><title>Arkism: {{.Text.Title}}</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;max-width:34rem;margin:2rem auto;padding:0 1rem;color:#1d1d1f}
h1{font-size:1.3rem}.box{border:1px solid #d0d0d5;border-radius:8px;padding:1rem;margin:1rem 0}
.warn{background:#fff4e5;border-color:#f0b35a}.err{background:#fdecea;border-color:#e0928a}
label,legend{display:block;margin:.6rem 0 .2rem;font-weight:600}fieldset{border:0;margin:.6rem 0;padding:0}legend{padding:0;margin-top:0}
input[type=text],input[type=password]{width:100%;padding:.45rem;box-sizing:border-box}
.choice{font-weight:400}button{padding:.5rem 1rem;margin:.8rem .5rem 0 0;font-size:1rem}code{word-break:break-all}
</style></head><body>
<h1>{{.Text.Title}}</h1>
{{if .Problem}}<div class="box err" role="alert" id="problem">{{.Problem}}</div>
{{end}}{{if .Request}}
<div class="box"><p><strong>{{.ClientName}}</strong> {{.Text.Wants}}</p>
<p>{{.Text.SendsBack}} <strong>{{.Host}}</strong><br><code>{{.Redirect}}</code></p>
<p>{{.Text.Requested}} {{if .Write}}{{.Text.RequestedWrite}}{{else}}{{.Text.RequestedRead}}{{end}}</p></div>
{{if .Loopback}}<div class="box warn">{{.Text.Loopback}}</div>{{end}}
<form method="post" action="/oauth/authorize" autocomplete="off">
<input type="hidden" name="request" value="{{.Request}}">
<label for="owner_token">{{.Text.Token}}</label>
<input type="password" id="owner_token" name="owner_token" required{{if .Problem}} autofocus aria-describedby="problem"{{end}}>
<label for="workspace_id">{{.Text.Workspace}}</label><input type="text" id="workspace_id" name="workspace_id" value="{{.Workspace}}" required>
<label for="project_id">{{.Text.Project}}</label><input type="text" id="project_id" name="project_id" value="{{.Project}}" required>
<fieldset><legend>{{.Text.Access}}</legend>
<label class="choice"><input type="radio" name="access" value="read"{{if ne .Access "write"}} checked{{end}}> {{.Text.Read}}</label>
{{if .Write}}<label class="choice"><input type="radio" name="access" value="write"{{if eq .Access "write"}} checked{{end}}> {{.Text.Write}}</label>{{end}}
</fieldset>
<p>{{.Text.Note}}</p>
<button type="submit" name="decision" value="approve">{{.Text.Approve}}</button>
<button type="submit" name="decision" value="deny" formnovalidate>{{.Text.Deny}}</button>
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
	h.Set("Vary", "Accept-Language")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = consentTemplate.Execute(w, v)
}
