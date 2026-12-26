package memory

import (
	"html/template"
	"net/http"

	"github.com/FelixBaek/arkism/internal/langnote"
)

// The consent page, in Korean or English by the browser's language. It is never framed
// (frame-ancestors 'none'), loads no remote resource, is never cached, and sends no referrer, so the
// code in the redirect and the token typed into it reach no third party. Its one script, allowed by a
// nonce, asks this server whether the owner has answered in the app and in which space; it never sees
// the code.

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
	Waiting    OAuthConnectRequest // the request the app shows; without an id there is only the token form
	Nonce      string              // of the script
}

// WaitURL is this page's own address while it waits.
func (v consentView) WaitURL() string { return "/oauth/authorize?request=" + v.Waiting.ID }

func newConsentView(t consentText, c OAuthClient, req oauthRequest, signed string) consentView {
	return consentView{Text: t, ClientName: c.Name, Redirect: req.RedirectURI, Host: redirectHost(req.RedirectURI), Loopback: loopbackRedirectHost(req.RedirectURI),
		Write: req.Access == "write", Request: signed}
}

// consentText is the page in one language.
type consentText struct {
	Lang, Title, Wants, SendsBack, Requested, RequestedRead, RequestedWrite, Loopback string
	Token, Workspace, Project, Access, Read, Write, Note, Approve, Deny               string

	// answering in the app
	InApp, OpenApp, OpenSpace, FindRequest, Compare, Number, SpaceNamed, SpaceOpen, Waits, Allowed, Ends, NoApp, WithToken, Cancel string

	// problems
	UnknownClient, BadRedirect, NotStarted, Unreadable, Expired, TooMany, Missing, BadScope, Refused, NotRecorded string
}

var consentEnglish = consentText{
	Lang: "en", Title: "Connect an assistant to Arkism",
	Wants:     "wants to use your Arkism memory through MCP.",
	SendsBack: "After you approve, Arkism sends you back to this address:",
	Requested: "Requested:", RequestedRead: "read only (arkism:read)", RequestedWrite: "read and write (arkism:read arkism:write)",
	Loopback: "This client receives the approval on this computer (a local address). Approve only if you started the connection yourself, here.",
	Token:    "Owner token", Workspace: "Workspace", Project: "Space", Access: "Access",
	Read:    "Read only: recall, search, skills and wiki",
	Write:   "Read and write: also save memories, work notes and documents",
	Note:    "The assistant gets its own short-lived key for this one space, never your owner token. You can revoke it at any time.",
	Approve: "Approve", Deny: "Deny",

	InApp:       "Allow it in the Arkism app",
	OpenApp:     "Open the Arkism app you are signed in to.",
	OpenSpace:   "Switch the app to this space:",
	FindRequest: "Go to Settings › Connection and find this request. Review shows it too.",
	Compare:     "Press Allow only if the number there is the same. If the app asks for a number, type the one below.",
	Number:      "Number",
	SpaceNamed:  "Space:",
	SpaceOpen:   "Space: the one open in the app when you allow it",
	Waits:       "Waiting for your answer. This page goes on by itself.",
	Allowed:     "Allowed. Space:",
	Ends:        "The request ends after 10 minutes.",
	NoApp:       "Too many requests are waiting to send this one to the app. Refuse the ones you did not start in the app under Settings › Connection and connect again, or try again in about 10 minutes.",
	WithToken:   "Can't use the app? Approve with the owner token",
	Cancel:      "Cancel",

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
	Requested: "요청한 권한:", RequestedRead: "읽기만 (arkism:read)", RequestedWrite: "읽고 쓰기 (arkism:read arkism:write)",
	Loopback: "이 앱은 이 컴퓨터의 로컬 주소로 승인 결과를 받아요. 지금 이 컴퓨터에서 직접 연결을 시작했을 때만 승인하세요.",
	Token:    "주인 토큰", Workspace: "작업 공간", Project: "공간", Access: "권한",
	Read:    "읽기만: 기억 찾기, 검색, 스킬, 위키",
	Write:   "읽고 쓰기: 기억, 작업 기록, 문서도 저장",
	Note:    "어시스턴트는 주인 토큰을 받지 않고, 이 공간에서만 쓰는 짧은 열쇠를 따로 받아요. 언제든 끊을 수 있어요.",
	Approve: "승인", Deny: "거절",

	InApp:       "Arkism 앱에서 허용해 주세요",
	OpenApp:     "로그인해 둔 Arkism 앱을 열어요.",
	OpenSpace:   "앱에서 이 공간으로 바꿔요:",
	FindRequest: "설정 › 연결에서 이 요청을 찾아요. 검토에도 나와요.",
	Compare:     "번호가 같을 때만 허용하기를 눌러요. 앱이 번호를 물으면 아래 번호를 입력해요.",
	Number:      "확인 번호",
	SpaceNamed:  "공간:",
	SpaceOpen:   "공간: 허용할 때 앱에 열려 있는 공간",
	Waits:       "답을 기다리고 있어요. 허용하면 저절로 넘어가요.",
	Allowed:     "허용했어요. 공간:",
	Ends:        "이 요청은 10분 뒤에 끝나요.",
	NoApp:       "기다리는 요청이 너무 많아서 앱으로 보내지 못했어요. 앱의 설정 › 연결에서 직접 시작하지 않은 요청을 거절하고 다시 연결하거나, 10분쯤 뒤에 다시 시도해 주세요.",
	WithToken:   "앱을 쓸 수 없나요? 주인 토큰으로 승인하기",
	Cancel:      "취소",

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
<meta name="referrer" content="no-referrer">{{if .Waiting.ID}}<noscript><meta http-equiv="refresh" content="5;url={{.WaitURL}}"></noscript>{{end}}<title>Arkism: {{.Text.Title}}</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;max-width:34rem;margin:2rem auto;padding:0 1rem;color:#1d1d1f}
h1{font-size:1.3rem}.box{border:1px solid #d0d0d5;border-radius:8px;padding:1rem;margin:1rem 0}
.warn{background:#fff4e5;border-color:#f0b35a}.err{background:#fdecea;border-color:#e0928a}
label,legend{display:block;margin:.6rem 0 .2rem;font-weight:600}fieldset{border:0;margin:.6rem 0;padding:0}legend{padding:0;margin-top:0}
input[type=text],input[type=password]{width:100%;padding:.45rem;box-sizing:border-box}
ol{padding-left:1.3rem;margin:.5rem 0}h2{font-size:1.1rem;margin:0}summary{cursor:pointer;padding:.5rem 0}
.number{font-size:2.4rem;font-weight:700;letter-spacing:.06em;font-variant-numeric:tabular-nums;margin:.2rem 0 .6rem}.host{font-size:1.25rem;overflow-wrap:anywhere}
.choice{font-weight:400}button{padding:.6rem 1.1rem;min-height:44px;margin:.8rem .5rem 0 0;font-size:1rem}code{word-break:break-all}
</style></head><body>
<h1>{{.Text.Title}}</h1>
{{if .Problem}}<div class="box err" role="alert" id="problem">{{.Problem}}</div>
{{end}}{{if .Request}}
<div class="box"><p><strong><bdi>{{.ClientName}}</bdi></strong> {{.Text.Wants}}</p>
<p>{{.Text.SendsBack}}<br><strong class="host">{{.Host}}</strong><br><code>{{.Redirect}}</code></p>
<p>{{.Text.Requested}} {{if .Write}}{{.Text.RequestedWrite}}{{else}}{{.Text.RequestedRead}}{{end}}</p>
{{if .Waiting.ID}}<p>{{if .Waiting.WorkspaceID}}{{.Text.SpaceNamed}} <bdi>{{.Waiting.WorkspaceID}} / {{.Waiting.ProjectID}}</bdi>{{else}}{{.Text.SpaceOpen}}{{end}}</p>{{end}}</div>
{{if .Loopback}}<div class="box warn">{{.Text.Loopback}}</div>{{end}}
{{if .Waiting.ID}}<div class="box" id="waiting" data-wait="{{.WaitURL}}"><h2>{{.Text.InApp}}</h2>
<ol><li>{{.Text.OpenApp}}</li>{{if .Waiting.WorkspaceID}}<li>{{.Text.OpenSpace}} <strong><bdi>{{.Waiting.WorkspaceID}} / {{.Waiting.ProjectID}}</bdi></strong></li>{{end}}<li>{{.Text.FindRequest}}</li><li>{{.Text.Compare}}</li></ol>
<div>{{.Text.Number}}</div><div class="number">{{.Waiting.Number}}</div>
<div role="status" id="state" data-allowed="{{.Text.Allowed}}">{{.Text.Waits}}</div><div>{{.Text.Ends}}</div>
<form method="post" action="/oauth/authorize"><input type="hidden" name="request" value="{{.Request}}">
<button type="submit" name="decision" value="deny">{{.Text.Cancel}}</button></form></div>
{{else}}<div class="box warn">{{.Text.NoApp}}</div>{{end}}
<details{{if .Problem}} open{{end}}><summary>{{.Text.WithToken}}</summary>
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
</form></details>
{{if .Waiting.ID}}<script nonce="{{.Nonce}}">
(() => {
  const url = document.getElementById("waiting").dataset.wait;
  let timer = 0, asking = false;
  history.replaceState(null, "", url); // a reload goes on waiting instead of opening another request
  const ask = async () => {
    if (asking) return;
    asking = true; clearTimeout(timer);
    try {
      const answer = await fetch(url + "&poll=1", { cache: "no-store" });
      const now = answer.ok ? await answer.json() : { state: "waiting" };
      if (now.state !== "waiting") {
        if (now.space) { // say where the assistant was let in before going on
          const line = document.getElementById("state");
          line.textContent = line.dataset.allowed + " " + now.space;
          await new Promise((done) => setTimeout(done, 1500));
        }
        location.replace(url);
        return;
      }
    } catch (_) { /* offline for a moment: asked again */ }
    asking = false; timer = setTimeout(ask, 3000);
  };
  timer = setTimeout(ask, 3000);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) ask(); }); // back from the app
})();
</script>{{end}}
{{end}}
</body></html>
`))

func oauthPage(w http.ResponseWriter, status int, v consentView) {
	h, csp := w.Header(), "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'"
	if v.Waiting.ID != "" {
		csp += "; script-src 'nonce-" + v.Nonce + "'; connect-src 'self'"
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	h.Set("Vary", "Accept-Language")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = consentTemplate.Execute(w, v)
}
