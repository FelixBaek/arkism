package gateway

import (
	"strings"

	"github.com/FelixBaek/arkism/internal/host"
)

// What a refused Chat or Responses request reads: the fixed code for programs, the field in param and one
// sentence for the person in message. Never upstream text.

// responsesFields are the Responses names of the Chat fields a request was translated to.
var responsesFields = map[string]string{"messages": "input", "max_tokens": "max_output_tokens",
	"max_completion_tokens": "max_output_tokens", "response_format": "text.format"}

// fieldAdvice is what to do about a refused field, by its last name.
var fieldAdvice = map[string]string{
	"store":                "must be false or left out: answers are not kept here",
	"previous_response_id": "is not supported: no conversation is kept here, send the earlier messages in input",
	"conversation":         "is not supported: no conversation is kept here, send the earlier messages in input",
	"strict":               "must be false: strict schemas are not enforced here",
}

var valueAdvice = map[string]string{"model": "must be provider/model or group/name", "n": "must be 1",
	"temperature": "must be a number from 0 to 1", "top_p": "must be a number from 0 to 1"}

var codeAdvice = map[string]string{
	"model_not_found":       "no connection on this host runs this model: check its name, the login and the model settings",
	"conversation_mismatch": "these messages continue a run that ended or ran on another model: start a new conversation",
	"upstream_http_401":     "the provider refused this host's login or key for the model",
	"upstream_http_402":     "the provider asks for a payment on this host's account",
	"upstream_http_403":     "the provider refused this host's login or key for the model",
	"upstream_http_404":     "the provider has no such model",
	"upstream_http_429":     "the provider limits this host's requests: try again later",
}

func chatRefusal(code, field string, status int, responses bool) []byte {
	out, _ := CodecError(code, status)
	base := get(out, "error").(host.Obj)
	code = get(base, "code").(string)
	head := field
	if end := strings.IndexAny(field, ".["); end >= 0 {
		head = field[:end]
	}
	if name := responsesFields[head]; responses && name != "" {
		field = name // the translated positions are not the caller's
	}
	field = strings.ToValidUTF8(field[:min(len(field), 200)], "") // an unknown name is the caller's own text
	text, param := code, any(nil)
	switch advice := codeAdvice[code]; {
	case advice != "":
		text += ": " + advice
	case upstreamRefusal.MatchString(code):
		text += ": the provider refused the request"
	case field != "":
		text += ": " + field + " " + refusedField(code, field)
	}
	if field != "" {
		param = field
	}
	return mustPy(host.Obj{{Key: "error", Value: host.Obj{{Key: "message", Value: text}, {Key: "type", Value: get(base, "type")},
		{Key: "param", Value: param}, {Key: "code", Value: code}}}})
}

func refusedField(code, field string) string {
	last := field[strings.LastIndexByte(field, '.')+1:]
	if advice := fieldAdvice[last]; advice != "" {
		return advice
	}
	if code == "unsupported_field" {
		return "is not supported here: leave it out"
	}
	if advice := valueAdvice[last]; advice != "" {
		return advice
	}
	return "is missing or has a value that is not accepted here"
}
