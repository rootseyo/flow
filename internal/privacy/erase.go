package privacy

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Atlassian documents account IDs as 1-128 letters, digits, "-" and ":".
var accountID = regexp.MustCompile(`^[A-Za-z0-9:-]{1,128}$`)

// validAccount excludes "unknown", which Atlassian returns for accounts it
// cannot name and which must not be reported.
func validAccount(id string) bool { return id != "unknown" && accountID.MatchString(id) }

func decode(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	err := decoder.Decode(&value)
	return value, err
}

func encode(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(value)
	return bytes.TrimSpace(out.Bytes()), err
}

func text(object map[string]any, key string) string {
	value, _ := object[key].(string)
	return value
}

// person returns the account an object describes: a Jira user, a mention in
// Atlassian Document Format, or a search result with its assignee.
func person(object map[string]any) (id string, keys []string) {
	if id = text(object, "accountId"); id != "" {
		return id, []string{"accountId", "displayName", "emailAddress", "publicName", "name", "email", "self", "timeZone", "locale", "avatarUrls"}
	}
	if id = text(object, "assigneeAccountId"); id != "" {
		return id, []string{"assigneeAccountId", "assignee"}
	}
	if attrs, ok := object["attrs"].(map[string]any); ok && object["type"] == "mention" {
		return text(attrs, "id"), nil
	}
	return "", nil
}

// Accounts calls found for every Atlassian account in a JSON document.
func Accounts(data []byte, found func(id string)) error {
	value, err := decode(data)
	if err != nil {
		return err
	}
	walk(value, func(object map[string]any) {
		if id, _ := person(object); validAccount(id) {
			found(id)
		}
	})
	return nil
}

func walk(value any, visit func(map[string]any)) {
	switch v := value.(type) {
	case map[string]any:
		visit(v)
		for _, item := range v {
			walk(item, visit)
		}
	case []any:
		for _, item := range v {
			walk(item, visit)
		}
	}
}

// eraser removes accounts from documents that belong together, such as the
// input and the step results of one run: a name found next to an account ID in
// one of them is removed from all of them.
type eraser struct {
	ids   map[string]bool
	names map[string]bool
}

func newEraser(ids []string) *eraser {
	e := &eraser{ids: map[string]bool{}, names: map[string]bool{}}
	for _, id := range ids {
		e.ids[id] = true
	}
	return e
}

func (e *eraser) learn(value any) {
	walk(value, func(object map[string]any) {
		id, _ := person(object)
		if !e.ids[id] {
			return
		}
		for _, key := range []string{"displayName", "emailAddress", "publicName", "assignee"} {
			if name := strings.TrimSpace(text(object, key)); name != "" {
				e.names[name] = true
			}
		}
		if attrs, ok := object["attrs"].(map[string]any); ok {
			if name := strings.TrimLeft(strings.TrimSpace(text(attrs, "text")), "@"); name != "" {
				e.names[name] = true
			}
		}
	})
}

// distinctive reports whether a name can be removed from the middle of a text.
// "Support" may be an account's name and an ordinary word, so such names are
// removed only where they are the whole value.
func distinctive(name string) bool {
	return strings.ContainsAny(name, " @") || (utf8.RuneCountInString(name) >= 3 && len(name) > utf8.RuneCountInString(name))
}

// Short IDs are matched only as whole JSON strings; real ones have 24 or more characters.
func needle(id string) string {
	if len(id) < 16 {
		return `"` + id + `"`
	}
	return id
}

func (e *eraser) text(value string) string {
	if e.ids[value] || e.names[strings.TrimSpace(value)] {
		return ""
	}
	for id := range e.ids {
		if len(id) >= 16 {
			value = strings.ReplaceAll(value, id, "")
		}
	}
	for name := range e.names {
		if distinctive(name) {
			value = strings.ReplaceAll(value, name, "")
		}
	}
	return value
}

// holds reports whether a field is named after one of the accounts.
func (e *eraser) holds(key string) bool {
	for id := range e.ids {
		if key == id || (len(id) >= 16 && strings.Contains(key, id)) {
			return true
		}
	}
	return false
}

func blank(value any) any {
	switch v := value.(type) {
	case string:
		return ""
	case map[string]any:
		for key, item := range v {
			v[key] = blank(item)
		}
	case []any:
		for i, item := range v {
			v[i] = blank(item)
		}
	}
	return value
}

// value erases in place. Values become empty strings instead of disappearing,
// so expressions that read them still find the field.
func (e *eraser) value(value any) any {
	switch v := value.(type) {
	case string:
		return e.text(v)
	case map[string]any:
		if id, keys := person(v); e.ids[id] {
			for _, key := range keys {
				if item, ok := v[key]; ok {
					v[key] = blank(item)
				}
			}
			if keys == nil {
				v["attrs"] = blank(v["attrs"])
			}
		}
		for key, item := range v {
			if e.holds(key) {
				delete(v, key)
				continue
			}
			v[key] = e.value(item)
		}
	case []any:
		for i, item := range v {
			v[i] = e.value(item)
		}
	}
	return value
}

// mentions reports whether a document names one of the accounts.
func (e *eraser) mentions(data []byte) bool {
	for id := range e.ids {
		if bytes.Contains(data, []byte(needle(id))) {
			return true
		}
	}
	return false
}
