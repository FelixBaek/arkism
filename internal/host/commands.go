package host

import (
	"fmt"
	"io"
	"slices"
)

// summaries is the one line `arkism --help` prints for each command. cmd/arkism tests that every
// registered command has one.
var summaries = map[string]string{
	"agents":                       "sync this host's agent MCP servers and plugins with Arkism",
	"archive-retention":            "tell a PC which of its exported session copies are safe to remove",
	"backup-archive":               "encrypt or decrypt a backup file",
	"backup-bundle":                "pack or unpack a database dump and its stored files",
	"backup-retention":             "remove encrypted backups past their keep time",
	"backup-snapshot":              "take a consistent database and file snapshot",
	"capture":                      "agent hooks: save prompts and answers, send queued work",
	"codegraph":                    "index a source tree and upload its symbols and call graph",
	"connect-info":                 "print the connection details the desktop app reads over SSH",
	"contract":                     "check work against the plan a person wrote for the repository",
	"crew":                         "run and manage workflows, experts, teams and model providers",
	"digests":                      "propose topic summaries and the user summary",
	"discord":                      "connect the workspace's Discord bots",
	"doctor":                       "check this computer's Arkism setup and repair what is safe",
	"eval":                         "measure recall quality with a file of questions",
	"evaluate-skill-candidate":     "compare a skill candidate with the version in use",
	"expire-candidates":            "expire memory candidates nobody reviewed in time",
	"export-zcode":                 "copy recent Zcode sessions to the sync folder",
	"gateway":                      "run the model gateway",
	"gateway-control":              "show or control the gateway service on this host",
	"git":                          "read and change GitHub repositories for the desktop app",
	"import-sessions":              "propose memories and skills from old agent conversations",
	"import-skills":                "import the reviewed skill catalog",
	"install-arkism":               "connect the agents on this computer to Arkism",
	"install-arkism-windows":       "older name of install-arkism",
	"maintain":                     "propose merging duplicate and conflicting memories",
	"memory-signals":               "recompute how well each memory has worked",
	"merge-proposals":              "propose merging new memory candidates into stored memories",
	"oauth":                        "sign in to or out of a model subscription",
	"project-skills":               "write approved skills into the agents' skill folders",
	"refresh-managed-agent-client": "update the agent client of a managed desktop",
	"reviews":                      "collect AI review results from pull requests",
	"server-check":                 "wait until the server runs the wanted version",
	"session-archive":              "collect, migrate or expire archived agent sessions",
	"skill-checks":                 "score the quality and security of installed skills",
	"skill-execution":              "run skill comparison jobs with registered profiles",
	"skill-gitops":                 "sync reviewed skills with a Git repository",
	"skill-review":                 "list, compare, approve or reject candidate skill versions",
	"skill-router":                 "run the MCP server agents use for memory, skills and work",
	"skill-trials":                 "run configured skill trials once",
	"skills":                       "list, resolve and install skills from the hub",
	"sync":                         "send queued writes and refresh the offline copy",
	"sync-skills":                  "send new and changed local skills to the hub",
	"uninstall-arkism":             "disconnect the agents on this computer from Arkism",
	"uninstall-arkism-windows":     "older name of uninstall-arkism",
	"usage-index":                  "report token, cost and tool counts per agent session",
	"version":                      "print the version of this binary",
	"windows":                      "agent hooks and MCP on a PC that reaches Arkism over SSH",
	"work-autosave":                "write a work checkpoint from an archived session",
	"work-pc-receiver":             "accept work events sent from a PC",
	"work-selection":               "choose the current work of a checkout",
}

func printUsage(w io.Writer) {
	names := make([]string, 0, len(commands))
	width := 0
	for name := range commands {
		names = append(names, name)
		width = max(width, len(name))
	}
	slices.Sort(names)
	fmt.Fprintln(w, "usage: arkism COMMAND [ARGS]\ncommands:")
	for _, name := range names {
		fmt.Fprintf(w, "  %-*s  %s\n", width, name, summaries[name])
	}
}
