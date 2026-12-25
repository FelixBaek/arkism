package crewrun

// Node kinds of the Figma v4 graph editor.
//
//	expert  A saved expert (crew record id in "expert", type agent/persona/template) does the step. Works like ai,
//	        with the expert's model, fallback model, effort and instructions as defaults; the node's own model,
//	        fallback_model, effort and instructions win (instructions add to the expert's).
//	team    A team meeting on a topic: team (team record id), topic (template, default "{{input}}"). Starts a
//	        meeting (trigger "workflow"), drives it here and outputs its conclusion
//	        {summary, decisions, todos, open_questions, meeting_id}.
//	        fence and done (the 실행 범위) are added to the topic; retries (0-3) holds a failed meeting again; access read
//	        lets it share a turn with other read nodes. A meeting that waits for a person fails the node,
//	        and so does one that has no conclusion within timeout (default 1h).
//	n8n     Sends the input to an n8n webhook: url, mode (sync: the answer is the output; async: the request carries
//	        callback_url and the node waits until n8n posts the result there, at most timeout, default 30m, which
//	        needs ARKISM_CREW public URL), message (body template, default {"input": …}).

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// backendName is a step's agent-runner connection: "" (and "local") is Arkism's own path.
func backendName(v string) string {
	if v = strings.TrimSpace(v); v == "local" {
		return ""
	}
	return v
}

// stepBackend is the connection a node would run on (its own, else its expert's).
func (e *Engine) stepBackend(n Node) string {
	if b := strings.TrimSpace(n.Config["backend"]); b != "" || n.Type != "expert" {
		return backendName(b)
	}
	it, _ := e.item(strings.TrimSpace(n.Config["expert"]))
	return backendName(it.Crew.Backend)
}

func (e *Engine) runExpert(ctx context.Context, x *runExec, n Node, input any) (result, error) {
	c := maps.Clone(n.Config)
	if c == nil {
		c = map[string]string{}
	}
	if flowContext(ctx) {
		c["access"] = cmp.Or(c["access"], "read")
		if c["access"] != "read" {
			return result{}, failf("flow_unsupported", "FLOW expert writes require an effect gateway")
		}
	}
	it, ok := e.roleItem(ctx, strings.TrimSpace(c["expert"]))
	if !ok || it.Crew.Type != "agent" && it.Crew.Type != "persona" && it.Crew.Type != "template" {
		return result{}, failf("bad_config", "전문가 %s를 찾지 못했어요", c["expert"])
	}
	c["model"] = cmp.Or(c["model"], it.Crew.Model)
	c["effort"] = cmp.Or(c["effort"], it.Crew.Effort)
	c["fallback_model"] = cmp.Or(c["fallback_model"], it.Crew.FallbackModel)
	c["instructions"] = joinText(it.Crew.Instructions, c["instructions"])
	if _, flow := ctx.Value(flowCallScopeKey{}).(flowCallScope); flow {
		applyFlowExpert(c, it.Crew, n.Config)
	}
	c["backend"] = cmp.Or(c["backend"], it.Crew.Backend) // the step's own choice wins; "local" picks Arkism's path
	delete(c, "persona")
	n.Config = c
	return e.runAI(ctx, x, n, input)
}

func applyFlowExpert(c map[string]string, role Crew, own map[string]string) {
	if own["model"] == "" && (role.ModelMode == "auto" || role.Model == "") {
		c["model"] = "auto"
	}
	c["instructions"] = joinText(role.Role, c["instructions"])
	if role.OutputFormat == "json" || role.OutputFormat == "markdown" {
		c["instructions"] = joinText(c["instructions"], "답은 "+role.OutputFormat+" 형식으로 써.")
	}
	if own["skills"] == "" {
		c["skills"] = strings.Join(role.Skills, ",")
	}
}

// MeetingCreator is the optional MeetingStore part that asks for a new meeting (Client implements it).
type MeetingCreator interface {
	CreateMeeting(ctx context.Context, teamID, title, topic string) (MeetingRecord, error)
}

// teamPoll is how often a team step looks at its meeting while another engine drives it or the server is away.
var teamPoll = 2 * time.Second

// runTeam holds one meeting for the node. 실행 범위: fence and done join the meeting topic, and a failed meeting is
// held again up to retries (0-3) times; one waiting on a person, a bad config, a timeout or a meeting that
// could not be closed is not repeated.
func (e *Engine) runTeam(ctx context.Context, c map[string]string, input any) (any, error) {
	retries := intIn(c["retries"], 0, 3, 0)
	for try := 0; ; try++ {
		out, err := e.runMeeting(ctx, c, input)
		var f *nodeError
		if err == nil || try >= retries || ctx.Err() != nil || !errors.As(err, &f) || f.code == "team_waiting" || f.code == "team_timeout" || f.code == "team_open" || f.code == "bad_config" {
			return out, err
		}
	}
}

func (e *Engine) runMeeting(ctx context.Context, c map[string]string, input any) (any, error) {
	mc, ok := e.Meetings.(MeetingCreator)
	if !ok {
		return nil, failf("bad_config", "이 실행기는 팀 회의를 만들 수 없어요")
	}
	team, ok := e.item(strings.TrimSpace(c["team"]))
	if !ok || team.Crew.Type != "team" {
		return nil, failf("bad_config", "팀 %s를 찾지 못했어요", c["team"])
	}
	topic := strings.TrimSpace(render(cmp.Or(c["topic"], "{{input}}"), input))
	if topic != "" {
		done := ""
		if v := strings.TrimSpace(c["done"]); v != "" {
			done = "완료 기준: " + v
		}
		topic = joinText(topic, fenceOf(c), done)
	}
	if topic == "" {
		return nil, failf("bad_config", "회의 주제가 비었어요")
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, durationOr(c["timeout"], time.Hour))
	defer cancel()
	rec, err := mc.CreateMeeting(ctx, team.ID, clip(team.Crew.Name, 100), clip(topic, 20000))
	if err != nil {
		return nil, failf("team", "회의를 만들지 못했어요")
	}
	e.holdMeeting(rec.ID)
	m, err := e.followMeeting(ctx, rec.ID)
	if err != nil {
		// The step ends without an answer, so its meeting must not go on being paid for.
		closed := e.closeMeeting(ctx, rec.ID)
		switch {
		case parent.Err() != nil:
			return nil, parent.Err()
		case ctx.Err() != nil:
			return nil, failf("team_timeout", "%s 회의가 정해진 시간 안에 끝나지 않았어요", team.Crew.Name)
		case !closed:
			return nil, failf("team_open", "회의를 진행하지 못했고 아직 닫지 못했어요: %s", clip(err.Error(), 200))
		}
		return nil, failf("team", "회의를 진행하지 못했어요: %s", clip(err.Error(), 200))
	}
	e.dropMeeting(rec.ID)
	switch {
	case m.Status == "concluded" && m.Conclusion != nil:
		return map[string]any{"summary": m.Conclusion.Summary, "decisions": m.Conclusion.Decisions, "todos": m.Conclusion.Todos,
			"open_questions": m.Conclusion.OpenQuestions, "meeting_id": rec.ID}, nil
	case m.Status == "waiting":
		return nil, failf("team_waiting", "%s 회의가 사람의 결정을 기다리며 멈췄어요", team.Crew.Name)
	}
	return nil, failf("team_failed", "%s 회의가 결론 없이 끝났어요 (%s)", team.Crew.Name, cmp.Or(m.EndedReason, m.Status))
}

// followMeeting drives a step's meeting until it ends or waits for a person. While the server is away it
// keeps to the same meeting; the step's own time limit is what ends the wait.
func (e *Engine) followMeeting(ctx context.Context, id string) (Meeting, error) {
	drive := true
	for {
		var err error
		if drive {
			err = e.DriveMeeting(ctx, id)
		}
		var rec MeetingRecord
		if err == nil {
			rec, err = e.Meetings.GetMeeting(ctx, id)
		}
		if ctx.Err() != nil {
			return Meeting{}, ctx.Err()
		}
		if err != nil && !transient(err) {
			return Meeting{}, err
		}
		m := rec.Meeting
		if err == nil && (terminalMeeting(m.Status) || m.Status == "waiting") {
			return m, nil
		}
		drive = err == nil && e.mayDrive(id, m) // another engine may have taken it
		select {
		case <-ctx.Done():
			return Meeting{}, ctx.Err()
		case <-time.After(teamPoll):
		}
	}
}

// meetingCloseWait bounds how long an ending step tries to close its meeting.
var meetingCloseWait = 10 * time.Second

// closeMeeting ends the meeting of a step that is over, also after the step's context ended. When the server
// cannot be reached the next polls try again. It reports whether the meeting is closed.
func (e *Engine) closeMeeting(ctx context.Context, id string) bool {
	e.changeStepMeeting(id, func(s *stepMeeting) { s.over = true })
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), meetingCloseWait)
	defer cancel()
	for wait := meetingSaveWait; ; wait *= 2 {
		rec, err := e.Meetings.GetMeeting(ctx, id)
		if err == nil && !terminalMeeting(rec.Meeting.Status) {
			m := rec.Meeting
			m.EndedReason = "error"
			if m.Status == "stopping" {
				m.EndedReason = "human_stop"
			}
			m.Status, m.Speaking, m.Waiting = "failed", "", nil
			_, err = e.Meetings.UpdateMeeting(ctx, MeetingRecord{ID: id, Revision: rec.Revision, Meeting: m}, e.meetingLease())
		}
		if err == nil {
			e.dropMeeting(id)
			return true
		}
		if !transient(err) && apiCode(err) != "revision_conflict" {
			e.log().Warn("crew meeting not closed", "meeting_id", id, "error", err.Error())
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
}

// stepMeeting is a meeting a workflow step holds: over once the step ended without closing it, and the lease
// this engine's last drive of it left.
type stepMeeting struct {
	over  bool
	lease *time.Time
}

func (e *Engine) holdMeeting(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.stepMeetings == nil {
		e.stepMeetings = map[string]stepMeeting{}
	}
	e.stepMeetings[id] = stepMeeting{}
}

func (e *Engine) dropMeeting(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	delete(e.stepMeetings, id)
}

func (e *Engine) changeStepMeeting(id string, change func(*stepMeeting)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if s, held := e.stepMeetings[id]; held {
		change(&s)
		e.stepMeetings[id] = s
	}
}

// mayDrive reports whether no other engine holds the meeting: nobody's lease is live, or it is still the
// one this engine's last drive left.
func (e *Engine) mayDrive(id string, m Meeting) bool {
	if m.Status == "pending" || m.LeaseUntil == nil || !m.LeaseUntil.After(e.now()) {
		return true
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	ours := e.stepMeetings[id].lease
	return ours != nil && ours.Equal(*m.LeaseUntil)
}

// heldByStep reports whether a workflow step of this engine holds the meeting, so a poll must not drive
// it, and closes it when that step is over.
func (e *Engine) heldByStep(ctx context.Context, id string) bool {
	e.mu.Lock()
	s, held := e.stepMeetings[id]
	e.mu.Unlock()
	if s.over {
		e.closeMeeting(ctx, id)
	}
	return held
}

// CreateMeeting asks Arkism for a meeting started by a workflow; the engine drives it.
func (c *Client) CreateMeeting(ctx context.Context, teamID, title, topic string) (MeetingRecord, error) {
	var out MeetingRecord
	err := c.do(ctx, "POST", "/v1/crew/meetings", map[string]any{"scope": c.Scope,
		"meeting": map[string]any{"team_id": teamID, "title": title, "topic": topic, "trigger": "workflow"}}, &out)
	return out, err
}

// n8nWaits holds the async n8n nodes by the SHA-256 of their one-time token until n8n posts the result to
// /callbacks/{token}; keying by the hash keeps the lookup from leaking the token through timing.
// shortcut: in memory only, so a restart settles the node as interrupted; keep it until n8n runs are long and common.
var n8nWaits sync.Map // sha256(token) → chan any

func (e *Engine) runN8N(ctx context.Context, c map[string]string, input any) (any, error) {
	u, err := url.Parse(strings.TrimSpace(render(c["url"], input)))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
		return nil, failf("bad_config", "n8n 웹훅 주소는 http(s)여야 해요")
	}
	async := c["mode"] == "async"
	limit := durationOr(c["timeout"], 30*time.Minute)
	body := map[string]any{"input": input}
	if t := strings.TrimSpace(c["message"]); t != "" {
		body = map[string]any{"input": render(t, input)}
	}
	var wait chan any
	if async {
		if e.PublicURL == "" {
			return nil, failf("bad_config", "결과를 받으려면 실행기의 공개 주소(PublicURL)가 필요해요")
		}
		b := make([]byte, 24)
		_, _ = rand.Read(b)
		token := hex.EncodeToString(b)
		wait = make(chan any, 1)
		key := tokenKey(token)
		n8nWaits.Store(key, wait)
		defer n8nWaits.Delete(key)
		body["callback_url"] = strings.TrimRight(e.PublicURL, "/") + "/callbacks/" + token
	}
	raw, _ := json.Marshal(body)
	rctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, "POST", u.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, failf("bad_config", "bad url")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.httpClientFor(limit).Do(req)
	if err != nil {
		return nil, failf("n8n", "request to %s failed", u.Host)
	}
	defer resp.Body.Close()
	b, err := readLimited(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, failf("n8n_status", "%s answered %d", u.Host, resp.StatusCode)
	}
	if !async {
		return parseOutput(b), nil
	}
	select {
	case v := <-wait:
		return v, nil
	case <-rctx.Done():
		return nil, failf("n8n_timeout", "n8n이 정해진 시간 안에 결과를 보내지 않았어요")
	}
}

func tokenKey(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// n8nCallback delivers an async n8n result; the token is the secret.
func n8nCallback(w http.ResponseWriter, r *http.Request) {
	v, ok := n8nWaits.Load(tokenKey(r.PathValue("token")))
	if !ok {
		writeJSON(w, 404, map[string]string{"code": "not_found"})
		return
	}
	body, ok := readBody(w, r)
	if !ok {
		return
	}
	select {
	case v.(chan any) <- body:
		writeJSON(w, 202, map[string]string{"ok": "true"})
	default:
		writeJSON(w, 409, map[string]string{"code": "conflict"})
	}
}
