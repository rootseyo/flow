package privacy

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	gone  = "5b10ac8d82e05b22cc7d4ef5"
	other = "557058:f58131cb-b67d-43c7-b30d-6b58d40bd077"
)

func TestAccounts(t *testing.T) {
	var found []string
	err := Accounts([]byte(`{"assignee":{"accountId":"`+gone+`"},"watchers":[{"accountId":"unknown"},{"accountId":""},{"accountId":"no spaces allowed"},{"accountId":7}],
		"description":{"type":"doc","content":[{"type":"mention","attrs":{"id":"`+other+`","text":"@Lee"}},{"type":"emoji","attrs":{"id":"1f600"}}]},
		"issues":[{"assignee":"Kim","assigneeAccountId":"short-id"}]}`), func(id string) { found = append(found, id) })
	slices.Sort(found)
	if err != nil || !slices.Equal(found, []string{other, gone, "short-id"}) {
		t.Fatalf("%v %v", found, err)
	}
}

func TestErase(t *testing.T) {
	document := []byte(`{"n":12345678901234567890,"summary":"Ask Kim Minji <now>","team":"Support",
		"assignee":{"accountId":"` + gone + `","displayName":"Kim Minji","emailAddress":"kim@example.test","active":true,"avatarUrls":{"48x48":"https://a.test/x.png"},"self":"https://j.test/user?accountId=` + gone + `"},
		"reporter":{"accountId":"` + other + `","displayName":"Lee Jisoo"},
		"link":"https://j.test/people/` + gone + `","by":{"` + gone + `":1},"id":"` + gone + `",
		"doc":{"type":"mention","attrs":{"id":"` + gone + `","text":"@Kim Minji"}},
		"issues":[{"key":"DEV-1","assignee":"Kim Minji","assigneeAccountId":"` + gone + `"},{"key":"DEV-2","assignee":"Lee Jisoo","assigneeAccountId":"` + other + `"}]}`)
	e := newEraser([]string{gone})
	if err := e.learnFrom(document); err != nil {
		t.Fatal(err)
	}
	out, err := e.clean(document)
	if err != nil {
		t.Fatal(err)
	}
	for _, left := range []string{gone, "Kim", "kim@", "a.test"} {
		if strings.Contains(string(out), left) {
			t.Errorf("%s is still in %s", left, out)
		}
	}
	for _, kept := range []string{"12345678901234567890", `"Ask  <now>"`, `"active":true`, "Lee Jisoo", other, "DEV-1", `"displayName":""`, `"assignee":""`, "Support"} {
		if !strings.Contains(string(out), kept) {
			t.Errorf("%s is missing in %s", kept, out)
		}
	}
	if !json.Valid(out) {
		t.Error("invalid JSON")
	}
}

func TestEraseNames(t *testing.T) {
	e := newEraser([]string{gone})
	if err := e.learnFrom([]byte(`[{"accountId":"`+gone+`","displayName":"Support"},{"accountId":"`+gone+`","displayName":"김민지"}]`), nil); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{
		"Support": "", "Support request": "Support request", "담당: 김민지님": "담당: 님", "": "",
	} {
		if got := e.text(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	// A short ID must not cut other values.
	short := newEraser([]string{"1"})
	if out, err := short.clean([]byte(`{"id":"1","count":"10"}`)); err != nil || string(out) != `{"count":"10","id":""}` {
		t.Errorf("%s %v", out, err)
	}
}

func TestCycle(t *testing.T) {
	for header, want := range map[string]time.Duration{
		"": DefaultCycle, "14": 14 * 24 * time.Hour, " 1 ": 24 * time.Hour, "604800": DefaultCycle, "86400": 24 * time.Hour,
		"0": DefaultCycle, "-3": DefaultCycle, "120": DefaultCycle, "soon": DefaultCycle, "99999999999": DefaultCycle,
	} {
		if got := cycle(header); got != want {
			t.Errorf("%q: %v", header, got)
		}
	}
}
