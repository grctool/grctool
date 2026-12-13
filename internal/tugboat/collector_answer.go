// Copyright 2024 GRCTool Authors
// SPDX-License-Identifier: Apache-2.0

package tugboat

import (
	"bytes"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// maxCollectorAnswer is the most of an answer that is read.
const maxCollectorAnswer = 1 << 20

// collectorOutcome is what an answer says about the file that was sent.
type collectorOutcome string

const (
	collectorAccepted collectorOutcome = "accepted"
	collectorRejected collectorOutcome = "rejected"
	collectorUnknown  collectorOutcome = "unknown"
)

// collectorRule is one row of the table in FEAT-010, word for word.
type collectorRule struct {
	outcome collectorOutcome
	answer  string
	applies func(code int, a *collectorAnswer) bool
}

// collectorRules decides every answer. The first row that applies counts. Only
// a rejection lets the next run send the file again by itself, so only HTTP 4xx
// is one: a success code with a no in its body leaves open what was stored.
var collectorRules = []collectorRule{
	{collectorUnknown, "The answer was cut off or is too long to read, and is not HTTP 4xx",
		func(code int, a *collectorAnswer) bool { return !a.complete && code/100 != 4 }},
	{collectorRejected, "HTTP 4xx that does not say yes",
		func(code int, a *collectorAnswer) bool { return code/100 == 4 && !a.yes }},
	{collectorAccepted, "HTTP 200 or 201 with an empty body",
		func(code int, a *collectorAnswer) bool { return isOKOrCreated(code) && a.empty }},
	{collectorAccepted, "HTTP 200 or 201 that says yes, with nothing that says no, waits or is unclear",
		func(code int, a *collectorAnswer) bool {
			return isOKOrCreated(code) && a.yes && !a.no && !a.unclear && !a.doubts
		}},
	{collectorAccepted, "HTTP 201 with a JSON object that has no success, status, message or error, also not in an inner object",
		func(code int, a *collectorAnswer) bool { return code == http.StatusCreated && a.object && !a.says }},
	{collectorUnknown, "Anything else: HTTP 200 that says no, HTTP 202, any other code, a redirect, a contradiction, broken JSON, or text that is neither",
		func(int, *collectorAnswer) bool { return true }},
}

func isOKOrCreated(code int) bool { return code == http.StatusOK || code == http.StatusCreated }

var (
	// What a status, or an answer or message of one word, can say.
	collectorYes     = []string{"accepted", "success", "succeeded", "successful", "ok", "created", "received", "submitted", "complete", "completed"}
	collectorNo      = []string{"failed", "failure", "error", "errors", "rejected", "invalid", "denied", "refused", "unsuccessful"}
	collectorWaiting = []string{"pending", "queued", "processing", "waiting", "awaiting", "progress", "unknown"}
	// What else the status of an inner object can be without casting doubt on
	// a success: that of a task or collector that takes files.
	collectorNeutral = []string{"open", "active", "enabled"}
	// Words in a sentence that keep a success from being clear.
	collectorDoubts = slices.Concat([]string{"not", "cannot", "unable", "cancelled", "canceled", "aborted", "incomplete", "partial", "partially",
		"failures", "fail", "fails", "reject", "rejection", "rejections", "dropped", "skipped", "ignored", "discarded", "blocked", "lost", "missing",
		"nothing", "timed", "timeout", "expired", "quarantined", "infected", "corrupt", "corrupted", "unsupported", "unauthorized", "forbidden", "conflict"}, collectorNo, collectorWaiting)
)

// collectorAnswer is what an answer says. A field can be there more than once.
type collectorAnswer struct {
	ID, Status, Message string

	code            int
	complete, empty bool
	object          bool // a JSON object
	says            bool // it has a success, status, message or error

	yes, no, unclear bool
	// A sentence is no answer by itself, but it can contradict one.
	doubts bool
}

func (a *collectorAnswer) outcome() collectorOutcome {
	for _, rule := range collectorRules {
		if rule.applies(a.code, a) {
			return rule.outcome
		}
	}
	return collectorUnknown
}

// readCollectorAnswer collects what an answer says. complete is false when not
// all of it could be read.
func readCollectorAnswer(code int, body string, complete bool) *collectorAnswer {
	body = strings.TrimSpace(body)
	a := &collectorAnswer{code: code, complete: complete, empty: complete && body == ""}
	if a.empty {
		return a
	}
	if fields, ok := jsonFields(body); ok {
		a.object = true
		a.readFields(fields, true)
		return a
	}
	a.Message = body
	var text string
	switch {
	case json.Unmarshal([]byte(body), &text) == nil:
		a.Message = text
	case body != "" && strings.ContainsRune("{[\"<", rune(body[0])):
		// A list, a page or broken JSON. Its words are no answer.
		a.unclear = true
		return a
	}
	a.sentence(a.Message)
	return a
}

type jsonField struct {
	name  string
	value json.RawMessage
}

// jsonFields lists the fields of a JSON object, repeated ones too, which
// decoding into a map would drop.
func jsonFields(body string) ([]jsonField, bool) {
	if !strings.HasPrefix(body, "{") || !json.Valid([]byte(body)) {
		return nil, false
	}
	decoder := json.NewDecoder(strings.NewReader(body))
	if _, err := decoder.Token(); err != nil {
		return nil, false
	}
	var fields []jsonField
	for decoder.More() {
		name, err := decoder.Token()
		if err != nil {
			return nil, false
		}
		field := jsonField{}
		field.name, _ = name.(string)
		if err := decoder.Decode(&field.value); err != nil {
			return nil, false
		}
		field.name = strings.ToLower(field.name)
		fields = append(fields, field)
	}
	return fields, true
}

// readFields reads the fields of the answer, or of an object inside it. What an
// inner object says can contradict the answer, but is not the answer.
func (a *collectorAnswer) readFields(fields []jsonField, top bool) {
	for _, field := range fields {
		var value any
		decoder := json.NewDecoder(bytes.NewReader(field.value))
		decoder.UseNumber()
		if decoder.Decode(&value) != nil {
			continue
		}
		text := scalarText(value)
		said := collectorAnswer{}
		switch field.name {
		case "success":
			a.says = true
			success, isBool := value.(bool)
			said.yes, said.no, said.unclear = isBool && success, isBool && !success, !isBool
		case "status":
			a.says = true
			if top && a.Status == "" {
				a.Status = text
			}
			said.word(text)
		case "error", "errors":
			said.no = !isEmptyJSON(value)
			a.says = a.says || said.no
		case "message", "detail":
			if isEmptyJSON(value) {
				break
			}
			a.says = true
			if top && a.Message == "" {
				a.Message = text
			}
			said.sentence(text)
			a.readInner(field.value)
		case "submission_id", "job_id", "id":
			if top && a.ID == "" {
				a.ID = text
			}
		default:
			a.readInner(field.value)
		}
		if !top {
			// What an inner object says is not the answer, but it can keep a
			// success from being clear. So does a status we do not know, such
			// as validationFailed: it may be about the file.
			neutral := slices.Contains(collectorNeutral, strings.ToLower(strings.TrimSpace(text)))
			said = collectorAnswer{no: said.no, doubts: said.doubts || said.unclear && !neutral && field.name == "status" ||
				said.unclear && field.name == "success" && !strings.EqualFold(text, "true")}
		}
		a.yes, a.no, a.unclear = a.yes || said.yes, a.no || said.no, a.unclear || said.unclear
		a.doubts = a.doubts || said.doubts
	}
}

// readInner reads the objects in a value, also those in a list.
func (a *collectorAnswer) readInner(value json.RawMessage) {
	if fields, ok := jsonFields(string(value)); ok {
		a.readFields(fields, false)
		return
	}
	var items []json.RawMessage
	if json.Unmarshal(value, &items) == nil {
		for _, item := range items {
			a.readInner(item)
		}
	}
}

// word reads a status.
func (a *collectorAnswer) word(text string) {
	word := strings.ToLower(strings.TrimRight(strings.TrimSpace(text), ".!"))
	switch {
	case slices.Contains(collectorYes, word):
		a.yes = true
	case slices.Contains(collectorNo, word):
		a.no = true
	default:
		a.unclear = true
	}
}

// A count can hide a failure beside it, as in "errors: 0 rejected: 2". So a
// message with a word or number that casts doubt is only harmless when all of it
// is made of the phrases below. Anything else in it, also a word they do not
// know, leaves the answer unknown.
const (
	countThing = `(?:counts?|files?|documents?|rows?|records?|uploads?)`
	countBad   = `(?:errors?|failures?|failed|rejected|rejections?|invalid|skipped|dropped|warnings?)`
	countGood  = `(?:accepted|received|created|submitted|completed?|succeeded|successful|stored|saved|processed|uploaded)`
	countZero  = `0+(?:[.,]0+)*%?`
	countAny   = `\d[\d.,]*`
	countMore  = `[\d.,]*[1-9][\d.,]*`
	// "errors: 0", "errors: 0 of 10 (0%)", "accepted: 1", "warnings: 3".
	countPair = `(?:(?:` + countThing + ` )?(?:` +
		countBad + `(?: ` + countThing + `)? [:=] (?:none|no|zero|` + countZero + `(?: (?:out )?(?:of|/) ` + countAny + `)?(?: \( ` + countZero + ` \))?)` +
		`|` + countGood + `(?: ` + countThing + `)? [:=] ` + countMore +
		`|warnings? [:=] ` + countAny + `))`
	// "file accepted", "1 file was stored successfully".
	countPraise = `(?:(?:` + countThing + `|` + countGood + `|` + countMore + `|success|ok|successfully|evidence|the|your|all|was|were|is|are|has|have|been|and|thanks|thank you)(?: |$))+`
	// "0 failed", "no errors", "stored without errors or warnings".
	countNone = `(?:(?:no|zero|0)|(?:` + countPraise + `)?(?:without|with (?:no|zero|0)))(?: any)?(?: ` + countThing + `)?(?: were)? ` +
		countBad + `(?: (?:or|and) ` + countBad + `)*(?: found)?`
)

var (
	wordInWord    = regexp.MustCompile(`(\p{Ll})(\p{Lu})`)
	sentenceToken = regexp.MustCompile(`\d+(?:[.,]\d+)*%?|\p{L}+|\n|[^\s\p{L}\d]`)
	harmless      = regexp.MustCompile(`^(?:` + countPair + `(?: ` + countPair + `)*(?: (?:no|zero|0) ` + countBad + `)?|` + countPraise + `|` + countNone + `)$`)
	// "8 of 10" and "8/10", but not a date.
	partOfTotal = regexp.MustCompile(`(?:^|[^\d/])(\d+) ?(?:(?:out )?of|/) ?(\d+)(?:[^\d/]|$)`)
	// A lone zero, not one in a time, a version or an ID.
	nothingDone = regexp.MustCompile(`(?:^|[^\w.:-]|\D:)0+(?:[.,]0+)?%?(?:[^\w:-]|$)|\b(?:no|none|zero|false)\b`)
	goodWord    = regexp.MustCompile(`^(?:` + countGood + `|success|ok)$`)
)

// doubtful reports whether a message keeps a success from being clear.
func doubtful(text string) bool {
	// A word such as validationFailed or files_accepted is two.
	text = strings.ToLower(strings.ReplaceAll(wordInWord.ReplaceAllString(text, "$1 $2"), "_", " "))
	tokens := sentenceToken.FindAllString(text, -1)
	suspect := nothingDone.MatchString(text) && slices.ContainsFunc(tokens, goodWord.MatchString) ||
		slices.ContainsFunc(tokens, func(token string) bool { return slices.Contains(collectorDoubts, token) })
	for rest := text; ; {
		part := partOfTotal.FindStringSubmatchIndex(rest)
		if part == nil {
			break
		}
		suspect = suspect || rest[part[2]:part[3]] != rest[part[4]:part[5]]
		rest = rest[part[5]:] // The mark after a total can be the one before the next.
	}
	if !suspect {
		return false
	}
	var phrase []string
	for i := 0; i <= len(tokens); i++ {
		if i < len(tokens) && !slices.Contains([]string{",", ";", "|", ".", "!", "\n"}, tokens[i]) {
			phrase = append(phrase, tokens[i])
			// "10 of 10" is 10.
			if n := len(phrase); n >= 3 && (phrase[n-2] == "of" || phrase[n-2] == "/") && phrase[n-3] == phrase[n-1] {
				phrase = phrase[:n-2]
			}
			continue
		}
		if len(phrase) > 0 && !harmless.MatchString(strings.Join(phrase, " ")) {
			return true
		}
		phrase = nil
	}
	return false
}

// sentence reads a message, or an answer that is only text.
func (a *collectorAnswer) sentence(text string) {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	lower := strings.ToLower(strings.TrimSpace(text))
	if len(words) == 1 || strings.HasPrefix(lower, "error:") || strings.HasPrefix(lower, "failure:") {
		a.yes = slices.Contains(collectorYes, words[0])
		a.no = slices.Contains(collectorNo, words[0])
		a.unclear = slices.Contains(collectorWaiting, words[0])
	}
	a.doubts = doubtful(text)
}

func scalarText(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case json.Number:
		return value.String()
	}
	return ""
}

// isEmptyJSON reports whether an error or message field holds nothing: null,
// false, zero, or a text, list or object without content.
func isEmptyJSON(value any) bool {
	switch value := value.(type) {
	case nil:
		return true
	case bool:
		return !value
	case json.Number:
		number, err := value.Float64()
		return err == nil && number == 0
	case string:
		return strings.TrimSpace(value) == ""
	case []any:
		return len(value) == 0
	case map[string]any:
		return len(value) == 0
	}
	return false
}
