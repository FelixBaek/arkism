package gateway

import "github.com/FelixBaek/arkism/internal/host"

// Common Chat and Responses clients write out fields that change nothing: defaults, null for "not set" and
// labels for the provider's own files. The two entrances leave those out before the strict translators run and
// never forward them; a field with an effect still reaches the translators, which refuse it by name.

var (
	chatLabels      = set("user", "safety_identifier", "prompt_cache_key", "prompt_cache_retention", "metadata", "seed")
	responsesLabels = set("user", "safety_identifier", "prompt_cache_retention")
)

func chatDefaults(body host.Obj) host.Obj {
	out := withoutDefaults(body, chatLabels)
	if messages, ok := get(out, "messages").([]any); ok {
		out.Set("messages", plainHistory(messages))
	}
	return out
}

// responsesDefaults also states what a missing store means here: no answer is kept.
func responsesDefaults(body host.Obj) host.Obj {
	out := withoutDefaults(body, responsesLabels)
	if !has(out, "store") {
		out.Set("store", false)
	}
	return out
}

func withoutDefaults(body host.Obj, labels map[string]bool) host.Obj {
	out := host.Obj{}
	for _, kv := range body {
		if kv.Value != nil && !labels[kv.Key] && !isDefault(kv.Key, kv.Value) {
			out = append(out, kv)
		}
	}
	return out
}

// isDefault reports a value that asks for what happens anyway.
func isDefault(key string, value any) bool {
	switch key {
	case "frequency_penalty", "presence_penalty", "top_logprobs":
		return isNumber(value) && number(value) == 0
	case "logprobs", "store":
		return value == false
	case "service_tier":
		return value == "auto" || value == "default"
	case "logit_bias":
		bias, ok := value.(host.Obj)
		return ok && len(bias) == 0
	case "modalities":
		kinds, ok := value.([]any)
		return ok && len(kinds) == 1 && kinds[0] == "text"
	case "response_format":
		format, ok := value.(host.Obj)
		return ok && len(format) == 1 && get(format, "type") == "text"
	}
	return false
}

// plainHistory leaves out what a reply carries besides its text and calls: clients send the whole reply back.
func plainHistory(messages []any) []any {
	out := make([]any, len(messages))
	for i, value := range messages {
		message, ok := value.(host.Obj)
		if !ok {
			out[i] = value
			continue
		}
		kept := host.Obj{}
		for _, kv := range message {
			calls, isList := kv.Value.([]any)
			empty := kv.Value == nil && kv.Key != "content" || kv.Key == "tool_calls" && isList && len(calls) == 0
			if !empty && kv.Key != "annotations" {
				kept = append(kept, kv)
			}
		}
		out[i] = kept
	}
	return out
}
