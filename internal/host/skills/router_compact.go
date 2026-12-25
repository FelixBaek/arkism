package skills

import "github.com/FelixBaek/arkism/internal/host"

// Lists of memories go to a model, which pays for every byte. compactRows leaves out what no tool takes
// as input and no reader uses: the hash of each source span, how the row was embedded, and the scope
// every row repeats. It returns that scope, for the answer to name once; a row of another scope keeps
// its own. browse_memory with an id still answers the whole record.
func compactRows(rows []any) any {
	var scope any
	for _, row := range rows {
		if s := field(row, "scope"); s != nil {
			scope = s
			break
		}
	}
	same := ""
	if scope != nil {
		same = host.MustDumps(scope, host.DumpOpts{})
	}
	for _, row := range rows {
		compactValue(row, same)
	}
	return scope
}

func compactValue(v any, scope string) {
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			compactValue(item, scope)
		}
	case host.Obj:
		for _, kv := range x {
			compactValue(kv.Value, scope)
		}
	case map[string]any:
		delete(x, "embedding")
		delete(x, "content_hash")
		if s := x["scope"]; s != nil && scope != "" && host.MustDumps(s, host.DumpOpts{}) == scope {
			delete(x, "scope")
		}
		delete(asMap(x["vector_match"]), "space")
		for key, item := range x {
			if key != "archive_messages" && key != "metadata" { // read_session_message takes the first whole; the user wrote the second
				compactValue(item, scope)
			}
		}
	}
}
