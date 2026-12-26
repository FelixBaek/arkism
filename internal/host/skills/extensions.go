package skills

import (
	"errors"
	"fmt"
	"os"
)

// ToolCallHook lets a program that embeds this package check every MCP tool call
// of the skill router before it runs, without a fork. There is no plugin loader:
// set it in an init function of the embedding program (compiled in). It sees the
// tool name and arguments and must not change them; an error refuses the call,
// and a panic counts as a refusal (fail closed). nil skips it.
var ToolCallHook func(name string, args map[string]any) error

var errToolRefused = errors.New("refused by extension")

// toolCallAllowed runs ToolCallHook; the refusal reason stays on stderr, never in the answer.
func toolCallAllowed(name string, args map[string]any) (err error) {
	if ToolCallHook == nil {
		return nil
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "arkism skill-router: tool hook panicked on %s\n", loggedTool(name))
			err = errToolRefused
		}
	}()
	if e := ToolCallHook(name, args); e != nil {
		fmt.Fprintf(os.Stderr, "arkism skill-router: tool hook refused %s\n", loggedTool(name))
		return errToolRefused
	}
	return nil
}

// loggedTool is the name for a log line: the declared one, never the text of the call.
func loggedTool(name string) string {
	for declared := range routerToolNames() {
		if declared == name {
			return declared
		}
	}
	return "an extension tool"
}

// toolArgs checks the argument object, then asks the extension hook.
func toolArgs(name string, argsAny any) (map[string]any, error) {
	if argsAny == nil { // "arguments": null is a call without arguments
		argsAny = map[string]any{}
	}
	args, ok := argsAny.(map[string]any)
	if !ok {
		return nil, rpcError{-32602, name + ": arguments must be an object"}
	}
	return args, toolCallAllowed(name, args)
}
