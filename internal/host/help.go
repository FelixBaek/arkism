package host

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

// commandHelp is one line of the command list. usage is set for a command that prints no help of its own:
// asking such a command for help must not run it.
type commandHelp struct{ name, summary, usage string }

type commandGroup struct {
	title    string
	commands []commandHelp
}

const (
	scopeArgs       = " --workspace-id ID --project-id ID [--user-id ID] [--agent-id ID]"
	scheduledServer = "The server is ARKISM_URL, the token MEMORY_API_TOKEN or else the file ARKISM_TOKEN_FILE names."
)

var commandGroups = []commandGroup{
	{"Set up and check this computer", []commandHelp{
		{"install-arkism", "connect the coding agents on this computer to Arkism", ""},
		{"uninstall-arkism", "undo install-arkism", ""},
		{"install-arkism-windows", "same as install-arkism (old name)", ""},
		{"uninstall-arkism-windows", "same as uninstall-arkism (old name)", ""},
		{"doctor", "check the connection, agents and waiting captures; --fix repairs them", ""},
		{"connect-info", "print the server address and token another device needs", ""},
		{"server-check", "wait until the server answers with a version", ""},
		{"version", "print the version", ""},
		{"oauth", "sign in to a model provider with a subscription", ""},
	}},
	{"Memory and sessions", []commandHelp{
		{"import-sessions", "learn from the agent sessions already on this computer", ""},
		{"sync", "send what waits in the write queue now and refresh the offline copy", ""},
		{"capture", "save memories from agent sessions (hook, drain, reflect, ...)", ""},
		{"digests", "propose topic summaries from approved memories", ""},
		{"maintain", "propose merges for memories that repeat or contradict", ""},
		{"merge-proposals", "propose store, merge or skip for new candidates", ""},
		{"memory-signals", "recompute how often each memory helped", "usage: arkism memory-signals" + scopeArgs + " [--max-batches N] [--url URL] [--execute]\nPreviews without --execute. " + scheduledServer},
		{"expire-candidates", "expire candidates nobody reviewed", "usage: arkism expire-candidates" + scopeArgs + " --retention-days N [--batch-size N] [--max-batches N] [--url URL] [--execute]\nPreviews without --execute. " + scheduledServer},
		{"session-archive", "collect, move, expire and restore full session transcripts", ""},
		{"archive-retention", "decide which local transcripts may be deleted", "usage: arkism archive-retention < request.json\nReads {\"version\": 1, \"items\": [...]} on stdin and prints a decision for each item. Deletes nothing."},
		{"export-zcode", "export ZCode sessions for capture", ""},
		{"usage-index", "report token and cost counts per session, never text", ""},
	}},
	{"Skills and agents", []commandHelp{
		{"skill-router", "the MCP server agents connect to", "usage: arkism skill-router [--http HOST:PORT]\nSpeaks MCP on stdin and stdout, or over HTTP with --http."},
		{"skills", "list, resolve and project skills from the hub", ""},
		{"import-skills", "import a folder of skills with a prepared catalog", "usage: arkism import-skills [--root DIR] [--catalog FILE] [--limit N] [--offset N] [--url URL] [--workspace ID] [--project ID] [--user ID] [--agent ID] [--execute]\nPreviews without --execute."},
		{"sync-skills", "import changed skill folders of this computer", "usage: arkism sync-skills [--installed-dir DIR ...] [--limit N] [--url URL] [--token-file FILE] [--workspace ID] [--project ID] [--user ID] [--execute]\nPreviews without --execute."},
		{"project-skills", "copy approved skills into the agents' own folders", ""},
		{"skill-review", "list, compare, approve or reject candidate versions", ""},
		{"skill-checks", "score and security-scan installed skill folders", ""},
		{"skill-gitops", "keep skills in a Git repository", "usage: arkism skill-gitops {push,pull} [--force] [--limit N] [--url URL] [--token-file FILE] [--workspace ID] [--project ID] [--user ID]"},
		{"agents", "apply MCP and plugin switches to the agents here", ""},
		{"contract", "check a repository's task contract", ""},
		{"codegraph", "index a repository so agents can look up callers", ""},
		{"reviews", "collect CI code reviews for the review screen", ""},
		{"eval", "measure recall and skill routing on your own questions", ""},
	}},
	{"FLOW and models", []commandHelp{
		{"crew", "run experts, teams and workflows", ""},
		{"discord", "connect Discord bots to experts and meetings", ""},
		{"gateway", "the local model gateway", "usage: arkism gateway\nServes OpenAI- and Anthropic-compatible requests on this computer until it is stopped."},
	}},
	{"Back up the server", []commandHelp{
		{"backup-snapshot", "dump the database and files", ""},
		{"backup-bundle", "pack or unpack a snapshot", ""},
		{"backup-archive", "encrypt or decrypt a bundle", ""},
		{"backup-retention", "delete old backups", ""},
		{"replay-deletions", "after a restore, delete again what was deleted since the backup", ""},
	}},
	{"Started by Arkism itself", []commandHelp{
		{"evaluate-skill-candidate", "score one skill proposal", ""},
		{"skill-trials", "run the queued skill trials", ""},
		{"skill-execution", "run one skill script in its sandbox", ""},
		{"gateway-control", "change gateway settings for the app", "usage: arkism gateway-control < request.json\nThe desktop app calls this."},
		{"git", "Git actions for the app", "usage: arkism git < request.json\nThe desktop app calls this."},
		{"windows", "hooks and MCP of a Windows computer that uses this server", ""},
		{"refresh-managed-agent-client", "replace the client the agents run after an update", "usage: arkism refresh-managed-agent-client\nThe desktop app calls this."},
		{"work-autosave", "save the work state of one archived session", ""},
		{"work-selection", "remember which work a folder belongs to", ""},
		{"work-pc-receiver", "receive a session from a PC", "usage: arkism work-pc-receiver < request.json\nThe server calls this."},
	}},
}

func helpFor(name string) (commandHelp, bool) {
	for _, group := range commandGroups {
		for _, c := range group.commands {
			if c.name == name {
				return c, true
			}
		}
	}
	return commandHelp{}, false
}

// ownHelp are the commands and subcommands that read --help themselves.
var ownHelp = map[string]bool{"backup-archive": true, "codegraph index": true, "crew": true}

// asksHelp reports whether args (a command and its arguments) ask for help: -h or --help anywhere before "--", or
// help as the only argument of the command or its subcommand. A subcommand that does not know the word would run,
// so the command's help is printed instead.
func asksHelp(args []string) bool {
	rest := args[1:]
	if end := slices.Index(rest, "--"); end >= 0 {
		rest = rest[:end]
	}
	if len(rest) == 0 {
		return false
	}
	if len(rest) == 1 {
		return helpWord(rest[0])
	}
	if ownHelp[args[0]] || ownHelp[args[0]+" "+args[1]] {
		return false
	}
	return slices.Contains(rest, "--help") || slices.Contains(rest, "-h") || len(rest) == 2 && rest[1] == "help"
}

func helpWord(arg string) bool { return arg == "--help" || arg == "-h" || arg == "help" }

func printCommands(out io.Writer) {
	fmt.Fprintln(out, "usage: arkism COMMAND [ARGS]")
	listed := map[string]bool{}
	for _, group := range commandGroups {
		var lines []string
		for _, c := range group.commands {
			listed[c.name] = true
			if _, ok := commands[c.name]; ok {
				lines = append(lines, fmt.Sprintf("  %-26s %s", c.name, c.summary))
			}
		}
		if len(lines) > 0 {
			fmt.Fprintf(out, "\n%s:\n%s\n", group.title, strings.Join(lines, "\n"))
		}
	}
	var rest []string
	for name := range commands {
		if !listed[name] {
			rest = append(rest, "  "+name)
		}
	}
	if len(rest) > 0 {
		slices.Sort(rest)
		fmt.Fprintf(out, "\nOther:\n%s\n", strings.Join(rest, "\n"))
	}
	fmt.Fprintln(out, "\narkism COMMAND --help explains one command.")
}

// printCommandHelp answers "arkism NAME --help" with exit code 0, whatever the command itself returns for it.
func printCommandHelp(name string, run Command, stdin io.Reader, stdout io.Writer) {
	c, _ := helpFor(name)
	if c.summary != "" {
		fmt.Fprintf(stdout, "arkism %s: %s\n\n", name, c.summary)
	}
	if c.usage != "" {
		fmt.Fprintln(stdout, c.usage)
		return
	}
	run([]string{"--help"}, stdin, stdout, stdout)
}
