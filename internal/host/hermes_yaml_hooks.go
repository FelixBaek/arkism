package host

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Hermes Agent's shell hooks are lists under the top-level hooks map of config.yaml, one per event:
//
//	hooks:
//	  pre_llm_call:
//	    - command: "/path/to/program hook"
//	      timeout: 30
//
// They are edited as text, like the MCP servers: one entry comes or goes and every other line stays.

// yamlHookEvent is one key of the hooks map; items are the entries of its list, as line ranges.
type yamlHookEvent struct {
	name   string
	line   int    // its key line
	value  string // what stands on the key line itself: a setting, or a list in flow style
	indent int    // of the dashes; -1 without items
	items  []yamlHookItem
}

type yamlHookItem struct {
	start, end int
	command    string
}

// take adds line i below the event's key to its list; false when it stands where no list has a line.
func (ev *yamlHookEvent) take(i, indent int, dash bool) bool {
	last := len(ev.items) - 1
	switch {
	case dash && (ev.indent < 0 && ev.value == "" || indent == ev.indent):
		ev.indent = indent
		ev.items = append(ev.items, yamlHookItem{start: i, end: i + 1})
	case last >= 0 && indent <= ev.indent:
		return false
	case last >= 0:
		ev.items[last].end = i + 1
	}
	return true
}

// yamlHooks reads the hooks map. Only the layout of its keys and lists is read, not what each entry says.
func yamlHooks(text string) (*yamlBlock, []yamlHookEvent, error) {
	b, err := yamlTop(text, "hooks")
	if err != nil {
		return nil, nil, err
	}
	var events []yamlHookEvent
	b.childInd = -1
	for i := b.from; i < b.to; i++ {
		l := b.lines[i]
		if l.blank {
			continue
		}
		if b.childInd < 0 {
			b.childInd = l.indent
		}
		said := strings.TrimLeft(l.text, " ")
		dash := said == "-" || strings.HasPrefix(said, "- ")
		if l.indent < b.childInd || strings.HasPrefix(strings.TrimLeft(said, "- "), "<<") || yamlNode(l.text) {
			return nil, nil, ErrYAMLLayout
		}
		if l.indent == b.childInd && !dash {
			m := yamlKeyLine.FindStringSubmatch(l.text)
			if m == nil || slices.ContainsFunc(events, func(e yamlHookEvent) bool { return e.name == yamlUnkey(m[2]) }) {
				return nil, nil, ErrYAMLLayout
			}
			events = append(events, yamlHookEvent{name: yamlUnkey(m[2]), line: i, value: strings.TrimSpace(yamlStripComment(m[3])), indent: -1})
		} else if len(events) == 0 || !events[len(events)-1].take(i, l.indent, dash) {
			return nil, nil, ErrYAMLLayout
		}
	}
	for e := range events {
		for k := range events[e].items {
			it := &events[e].items[k]
			it.command = yamlItemCommand(b.lines[it.start:it.end])
		}
	}
	return b, events, nil
}

// yamlItemCommand is the command of a list entry, "" when it has none. A long one may go on over the next lines.
func yamlItemCommand(lines []yamlLine) string {
	first := strings.Replace(lines[0].text, "-", " ", 1)
	indent := len(first) - len(strings.TrimLeft(first, " "))
	value, reading := "", false
	for i, l := range lines {
		text := l.text
		if i == 0 {
			text = first
		} else if l.blank && !reading {
			continue
		}
		at := len(text) - len(strings.TrimLeft(text, " "))
		if at > indent && reading {
			more := strings.TrimSpace(text)
			if folded, escaped := strings.CutSuffix(value, `\`); escaped && strings.HasPrefix(value, `"`) {
				value = folded + strings.TrimPrefix(more, `\`)
			} else {
				value += " " + more
			}
			continue
		}
		if reading {
			break
		}
		if m := yamlKeyLine.FindStringSubmatch(text); m != nil && at == indent && yamlUnkey(m[2]) == "command" {
			value, reading = strings.TrimSpace(yamlStripComment(m[3])), true
		}
	}
	command, _ := yamlScalar(value).(string)
	return strings.TrimSpace(command)
}

// YAMLHookCommands are the commands Hermes Agent's config.yaml runs for each event.
func YAMLHookCommands(text string) (map[string][]string, error) {
	_, events, err := yamlHooks(text)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, ev := range events {
		for _, it := range ev.items {
			out[ev.name] = append(out[ev.name], it.command)
		}
	}
	return out, nil
}

// YAMLHookAdd puts one entry at the end of an event's list, creating the list and the map when there are none.
func YAMLHookAdd(text, event, command string, timeout int) (string, error) {
	b, events, err := yamlHooks(text)
	if err != nil {
		return "", err
	}
	entry := func(indent int) string {
		pad := strings.Repeat(" ", indent)
		return pad + "- command: " + yamlQuote(command) + "\n" + pad + "  timeout: " + strconv.Itoa(timeout) + "\n"
	}
	indent := 2
	if b.childInd > 0 {
		indent = b.childInd
	}
	block := strings.Repeat(" ", indent) + event + ":\n" + entry(indent+2)
	if b.key < 0 {
		return yamlEnded(text) + "hooks:\n" + block, nil
	}
	if b.empty {
		k := b.lines[b.key]
		return text[:k.start] + "hooks:\n" + block + text[k.end:], nil
	}
	k := slices.IndexFunc(events, func(e yamlHookEvent) bool { return e.name == event })
	if k < 0 {
		return yamlInsert(text, b.lines[b.to-1].end, block), nil
	}
	ev := events[k]
	if len(ev.items) > 0 {
		return yamlInsert(text, b.lines[ev.items[len(ev.items)-1].end-1].end, entry(ev.indent)), nil
	}
	if ev.value != "" && ev.value != "[]" && ev.value != "null" && ev.value != "~" {
		return "", ErrYAMLLayout // a list in flow style
	}
	l := b.lines[ev.line]
	return text[:l.start] + block + text[l.end:], nil
}

// YAMLHookRemove takes the event's entries out whose command is mine. A list left without entries goes too, and so
// does the map; nothing else changes.
func YAMLHookRemove(text, event string, mine func(command string) bool) (string, error) {
	b, events, err := yamlHooks(text)
	if err != nil {
		return "", err
	}
	k := slices.IndexFunc(events, func(e yamlHookEvent) bool { return e.name == event })
	if k < 0 {
		return text, nil
	}
	drop := map[int]bool{} // lines
	left := 0
	for _, it := range events[k].items {
		if !mine(it.command) {
			left++
			continue
		}
		for i := it.start; i < it.end; i++ {
			drop[i] = true
		}
	}
	if len(drop) == 0 {
		return text, nil
	}
	if left == 0 {
		drop[events[k].line] = true
	}
	var out strings.Builder
	for i, l := range b.lines {
		switch {
		case drop[i]:
		case i == b.key && left == 0 && len(events) == 1:
			if rest := text[b.lines[b.to-1].end:]; strings.TrimSpace(rest) != "" {
				out.WriteString("hooks: {}\n")
			}
		default:
			out.WriteString(text[l.start:l.end])
		}
	}
	return out.String(), nil
}

func yamlEnded(text string) string {
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return text
}

func yamlInsert(text string, at int, block string) string {
	return yamlEnded(text[:at]) + block + text[at:]
}

// HermesHookEvents are the events of Hermes Agent that Arkism listens to: before the model reads the person's words,
// and after it answered.
var HermesHookEvents = []string{"pre_llm_call", "post_llm_call"}

const hermesHookArgs = " windows hook hermes"

// HermesHookCommand is the command line for client. Hermes splits it itself; with forward slashes every version of
// it does so alike on Windows.
func HermesHookCommand(client string) string {
	return `"` + filepath.ToSlash(client) + `"` + hermesHookArgs
}

// HermesHookClient is the program a hook command of Arkism starts, "" for any other command.
func HermesHookClient(command string) string {
	program, ours := strings.CutSuffix(command, hermesHookArgs)
	if !ours {
		return ""
	}
	return strings.Trim(program, `"`)
}

// HermesHooksWaiting are the events whose hook of Arkism stands in config.yaml while the person has not allowed it
// in Hermes yet. Hermes asks for each one and keeps the answer; Arkism only reads it.
func HermesHooksWaiting(home string) (events []string) {
	raw, _ := os.ReadFile(filepath.Join(home, "config.yaml"))
	config := strings.TrimPrefix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\uFEFF")
	for _, l := range yamlLines(config) {
		if m := yamlTopKeyLine.FindStringSubmatch(l.text); m != nil && m[1] == "hooks_auto_accept" {
			switch strings.ToLower(strings.Trim(strings.TrimSpace(yamlStripComment(m[2])), `"'`)) {
			case "true", "yes", "on", "1":
				return nil
			}
		}
	}
	commands, err := YAMLHookCommands(config)
	if err != nil {
		return nil
	}
	approvals := anyList(ReadJSONFile(filepath.Join(home, "shell-hooks-allowlist.json"), 1<<20)["approvals"])
	for _, event := range HermesHookEvents {
		for _, command := range commands[event] {
			if HermesHookClient(command) != "" && !slices.ContainsFunc(approvals, func(a any) bool {
				m, _ := a.(map[string]any)
				return m["event"] == event && m["command"] == command
			}) {
				events = append(events, event)
			}
		}
	}
	return events
}
