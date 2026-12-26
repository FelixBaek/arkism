package skills

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// In which conversation a memory was said: what recall and trace_memory_sources show of it, and what
// remember tells the server about the chat it runs in.

// conversationKeys is what an agent sees of a conversation, in this order. The folder, the machine and
// the session ids stay out: they cost words and an agent does not need them to name it.
var conversationKeys = []string{"agent", "app", "title", "project", "url", "at", "archive_id"}

// conversationBrief is a conversation as the server told it, cut to what helps an agent name it.
// full_text is left out when there never was a text to read.
func conversationBrief(raw any) host.Obj {
	c := asMap(raw)
	if c == nil {
		return nil
	}
	out := host.Obj{}
	if c["known"] == false {
		out.Set("known", false)
	}
	for _, k := range conversationKeys {
		if v := str(c[k]); v != "" {
			out.Set(k, v)
		}
	}
	if v := str(c["full_text"]); v != "" && v != "none" {
		out.Set("full_text", v)
	}
	return out
}

// memoryConversations asks the server for the conversations of memories, by memory id. It is an extra:
// an older server, a refusal or a lost connection leaves the answer without them.
func memoryConversations(ids []string) map[string]map[string]any {
	if len(ids) == 0 {
		return nil
	}
	res, err := routerRequest("/v1/memories/conversations", map[string]any{"scope": host.Scope(), "ids": ids})
	if err != nil {
		return nil
	}
	out := map[string]map[string]any{}
	for _, raw := range asList(res["items"]) {
		if item := asMap(raw); str(item["id"]) != "" {
			out[str(item["id"])] = item
		}
	}
	return out
}

// conversationFields is one memory's conversation and, for a merged one, its further conversations.
func conversationFields(item map[string]any) host.Obj {
	out := host.Obj{}
	if first := conversationBrief(item["conversation"]); len(first) > 0 {
		out.Set("conversation", first)
	}
	var others []any
	for _, raw := range asList(item["other_conversations"]) {
		if c := conversationBrief(raw); len(c) > 0 {
			others = append(others, c)
		}
	}
	if len(others) > 0 {
		out.Set("other_conversations", others)
	}
	return out
}

// addConversations says for every recalled memory in which conversation it was said. One request serves
// them all.
func addConversations(answer host.Obj) {
	memories := asList(objGet(answer, "memories"))
	var ids []string
	for _, m := range memories {
		if row, ok := m.(host.Obj); ok {
			if id := str(objGet(row, "id")); id != "" && !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	found := memoryConversations(ids)
	for i, m := range memories {
		if row, ok := m.(host.Obj); ok {
			memories[i] = append(row, conversationFields(found[str(objGet(row, "id"))])...)
		}
	}
}

// recallWithConversations is the recall tool: the memories and, for each, where it was said.
func recallWithConversations(args map[string]any) (host.Obj, error) {
	out, err := recallTool(args)
	if err == nil {
		addConversations(out)
	}
	return out, err
}

// traceWithConversation is the trace_memory_sources tool: the sources and the conversation they are from.
func traceWithConversation(memoryID any) (map[string]any, error) {
	out, err := traceMemorySources(memoryID)
	if err != nil || out == nil {
		return out, err
	}
	id := str(memoryID)
	for _, kv := range conversationFields(memoryConversations([]string{id})[id]) {
		if _, taken := out[kv.Key]; !taken {
			out[kv.Key] = kv.Value
		}
	}
	return out, nil
}

const conversationTitleMax, conversationURLMax = 200, 2048

// rememberConversation reads what the agent says about the chat it is in. The server checks both again.
func rememberConversation(args map[string]any) (map[string]any, error) {
	out := map[string]any{}
	for _, k := range []string{"conversation_title", "conversation_url"} {
		raw, given := args[k]
		if !given || raw == nil {
			continue
		}
		v, ok := raw.(string)
		if !ok {
			return nil, errors.New(k + " must be a text")
		}
		if v = pyStrip(v); v != "" {
			out[k] = v
		}
	}
	if host.Len(str(out["conversation_title"])) > conversationTitleMax {
		return nil, errors.New("conversation_title must be at most 200 characters")
	}
	if link := str(out["conversation_url"]); link != "" && (!strings.HasPrefix(link, "https://") || len(link) > conversationURLMax) {
		return nil, errors.New("conversation_url must be an https link of at most 2048 characters")
	}
	return out, nil
}

// dropConversationNames takes the title and link out of an event an older server refused for not
// knowing them, and says whether it is worth sending again. Any other refusal stands.
func dropConversationNames(event map[string]any, err error) bool {
	if err == nil || host.HTTPCode(err) != http.StatusBadRequest || !strings.Contains(err.Error(), `unknown field "conversation_`) {
		return false
	}
	delete(event, "conversation_title")
	delete(event, "conversation_url")
	return true
}
