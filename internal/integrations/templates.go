package integrations

import (
	"encoding/json"
	"strings"
)

// Template is a ready-made workflow. Its definition uses placeholders that the
// editor fills in before creating the workflow:
//
//   - "$jira", "$confluence", "$gmail" as a connectionId: the connection the user picks.
//   - "@@key@@" inside a string: the localized text for key (web/src/locale.ts),
//     escaped for a single-quoted CEL string.
//
// Names and descriptions are localized in the web client as template_<id> and
// template_<id>_description.
type Template struct {
	ID string `json:"id"`
	// Start is the trigger family: jira, schedule or manual.
	Start string `json:"start"`
	// Apps lists the connectors whose connections the template needs.
	Apps       []string        `json:"apps"`
	Definition json.RawMessage `json:"definition"`
	Layout     json.RawMessage `json:"layout"`
}

// row lays nodes out left to right.
func row(ids ...string) json.RawMessage {
	nodes := map[string]map[string]int{}
	for i, id := range ids {
		nodes[id] = map[string]int{"x": 80 + i*280, "y": 120}
	}
	data, _ := json.Marshal(map[string]any{"nodes": nodes})
	return data
}

func template(id, start string, apps []string, nodes string, edges string, order ...string) Template {
	definition := `{"schemaVersion":1,"nodes":[` + nodes + `],"edges":[` + edges + `]}`
	if !json.Valid([]byte(definition)) {
		panic("integrations: invalid template " + id)
	}
	return Template{ID: id, Start: start, Apps: apps, Definition: json.RawMessage(definition), Layout: row(order...)}
}

// Templates returns the template catalogue. Every template is validated by tests.
func Templates() []Template {
	jiraHigh := `{"id":"trigger","type":"jira.trigger","config":{"connectionId":"$jira","events":["jira.issue.created"],"jql":"priority in (Highest, High)","interval":300}}`
	return []Template{
		template("urgent_comment", "jira", []string{"jira"},
			jiraHigh+`,{"id":"comment","type":"jira.addComment","config":{"connectionId":"$jira","issue":"input.resourceKey","text":"'@@tpl_urgent_comment_text@@'"}}`,
			`{"from":"trigger","to":"comment"}`, "trigger", "comment"),
		template("started_comment", "jira", []string{"jira"},
			`{"id":"trigger","type":"jira.trigger","config":{"connectionId":"$jira","events":["jira.issue.transitioned"],"jql":"statusCategory = \"In Progress\"","interval":300}},`+
				`{"id":"comment","type":"jira.addComment","config":{"connectionId":"$jira","issue":"input.resourceKey","text":"'@@tpl_started_comment_text@@'"}}`,
			`{"from":"trigger","to":"comment"}`, "trigger", "comment"),
		template("urgent_mail", "jira", []string{"jira", "gmail"},
			jiraHigh+`,{"id":"mail","type":"gmail.sendEmail","config":{"connectionId":"$gmail","to":"''","subject":"'[' + input.resourceKey + '] @@tpl_urgent_mail_subject@@'","body":"'@@tpl_urgent_mail_body@@ ' + input.resourceKey"}}`,
			`{"from":"trigger","to":"mail"}`, "trigger", "mail"),
		template("unassigned_digest", "schedule", []string{"jira", "gmail"},
			`{"id":"schedule","type":"core.schedule","config":{"cron":"0 9 * * 1-5","timeZone":"Asia/Seoul"}},`+
				`{"id":"search","type":"jira.searchIssues","config":{"connectionId":"$jira","query":"'assignee is EMPTY AND statusCategory != Done ORDER BY priority DESC'","maxResults":20}},`+
				`{"id":"any","type":"core.condition","config":{"expression":"nodes.search.count > 0"}},`+
				`{"id":"mail","type":"gmail.sendEmail","config":{"connectionId":"$gmail","to":"''","subject":"'@@tpl_digest_subject@@'","body":"'@@tpl_digest_intro@@\\n\\n' + nodes.search.text"}}`,
			`{"from":"schedule","to":"search"},{"from":"search","to":"any"},{"from":"any","to":"mail","when":"true"}`,
			"schedule", "search", "any", "mail"),
		template("weekly_report", "schedule", []string{"jira", "confluence"},
			`{"id":"schedule","type":"core.schedule","config":{"cron":"0 17 * * 5","timeZone":"Asia/Seoul"}},`+
				`{"id":"search","type":"jira.searchIssues","config":{"connectionId":"$jira","query":"'statusCategory = Done AND resolved >= -7d ORDER BY resolved DESC'","maxResults":50}},`+
				`{"id":"page","type":"confluence.createPage","config":{"connectionId":"$confluence","space":"'TEAM'",`+
				`"title":"'@@tpl_weekly_title@@ ' + string(timestamp(input.payload.scheduledAt).getFullYear('Asia/Seoul')) + '-' + string(timestamp(input.payload.scheduledAt).getMonth('Asia/Seoul') + 1) + '-' + string(timestamp(input.payload.scheduledAt).getDate('Asia/Seoul'))",`+
				`"body":"nodes.search.count == 0 ? '@@tpl_weekly_empty@@' : nodes.search.text"}}`,
			`{"from":"schedule","to":"search"},{"from":"search","to":"page"}`, "schedule", "search", "page"),
		template("manual_comment", "manual", []string{"jira"},
			`{"id":"start","type":"core.trigger","config":{}},`+
				`{"id":"comment","type":"jira.addComment","config":{"connectionId":"$jira","issue":"input.issue","text":"input.message"}}`,
			`{"from":"start","to":"comment"}`, "start", "comment"),
		template("manual_page", "manual", []string{"confluence"},
			`{"id":"start","type":"core.trigger","config":{}},`+
				`{"id":"page","type":"confluence.createPage","config":{"connectionId":"$confluence","space":"input.space","title":"input.title","body":"input.body"}}`,
			`{"from":"start","to":"page"}`, "start", "page"),
		template("manual_mail", "manual", []string{"gmail"},
			`{"id":"start","type":"core.trigger","config":{}},`+
				`{"id":"mail","type":"gmail.sendEmail","config":{"connectionId":"$gmail","to":"input.to","subject":"input.subject","body":"input.body"}}`,
			`{"from":"start","to":"mail"}`, "start", "mail"),
	}
}

// Instantiate fills a template's placeholders. It mirrors what the editor does
// and is used by tests.
func (t Template) Instantiate(connections map[string]string, text func(key string) string) json.RawMessage {
	document := string(t.Definition)
	for app, id := range connections {
		document = strings.ReplaceAll(document, `"$`+app+`"`, `"`+id+`"`)
	}
	for {
		start := strings.Index(document, "@@")
		if start < 0 {
			break
		}
		end := strings.Index(document[start+2:], "@@")
		if end < 0 {
			break
		}
		key := document[start+2 : start+2+end]
		value := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(text(key))
		encoded, _ := json.Marshal(value)
		document = document[:start] + string(encoded[1:len(encoded)-1]) + document[start+2+end+2:]
	}
	return json.RawMessage(document)
}
