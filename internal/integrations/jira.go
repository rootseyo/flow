// Package integrations registers connector-provided workflow node types with
// the workflow core. It is the only place that joins the two.
package integrations

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/internal/schedule"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/jackc/pgx/v5/pgtype"
)

const JiraTrigger = "jira.trigger"

// JiraTriggerSchema is the configuration form of the Jira polling trigger.
var JiraTriggerSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["connectionId", "events", "jql", "interval"],
  "properties": {
    "connectionId": {"type": "string", "pattern": "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$", "x-options": "connections", "x-connector": "jira"},
    "events": {"type": "array", "minItems": 1, "uniqueItems": true,
      "items": {"type": "string", "enum": ["jira.issue.created", "jira.issue.updated", "jira.issue.transitioned"]},
      "default": ["jira.issue.created"]},
    "jql": {"type": "string", "minLength": 1, "maxLength": 2000},
    "fields": {"type": "array", "maxItems": 20, "uniqueItems": true,
      "items": {"type": "string", "pattern": "^([A-Za-z]{1,32}|customfield_[0-9]{1,10})$"}},
    "interval": {"type": "integer", "minimum": 30, "maximum": 86400, "default": 300},
    "initialSync": {"type": "string", "enum": ["start_from_now", "start_from_date"], "default": "start_from_now"},
    "startAt": {"type": "string", "maxLength": 40},
    "includeSelfChanges": {"type": "boolean", "default": false}
  }
}`)

// ScheduleSchema configures the cron trigger.
var ScheduleSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["cron"],
  "properties": {
    "cron": {"type": "string", "minLength": 1, "maxLength": 100, "default": "0 9 * * 1-5"},
    "timeZone": {"type": "string", "minLength": 1, "maxLength": 64, "default": "UTC"}
  }
}`)

// TriggerConfig is the decoded jira.trigger configuration.
type TriggerConfig struct {
	ConnectionID string    `json:"connectionId"`
	Events       []string  `json:"events"`
	JQL          string    `json:"jql"`
	Fields       []string  `json:"fields"`
	Interval     int32     `json:"interval"`
	InitialSync  string    `json:"initialSync"`
	StartAt      time.Time `json:"-"`
	// IncludeSelf also delivers changes made by BrightFlow's own actions.
	IncludeSelf bool `json:"includeSelfChanges"`
}

// ParseTrigger validates a jira.trigger configuration beyond its schema.
func ParseTrigger(config map[string]any) (TriggerConfig, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return TriggerConfig{}, err
	}
	var raw struct {
		TriggerConfig
		StartAt string `json:"startAt"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return TriggerConfig{}, errors.New("invalid trigger configuration")
	}
	c := raw.TriggerConfig
	if err := jira.ValidScope(c.JQL); err != nil {
		return c, errors.New("jql must be a JQL filter without ORDER BY")
	}
	for _, field := range c.Fields {
		if !jira.ValidField(field) {
			return c, errors.New("unsupported field " + field)
		}
	}
	if len(c.Fields) > 0 && !slices.Contains(c.Events, jira.EventIssueUpdated) && !slices.Contains(c.Events, jira.EventIssueTransitioned) {
		return c, errors.New("fields filter updated or transitioned events only")
	}
	if c.InitialSync == "" {
		c.InitialSync = "start_from_now"
	}
	if c.InitialSync == "start_from_date" {
		if c.StartAt, err = time.Parse(time.RFC3339, raw.StartAt); err != nil {
			return c, errors.New("startAt must be an RFC 3339 timestamp")
		}
		if c.StartAt.After(time.Now()) || time.Since(c.StartAt) > 30*24*time.Hour {
			return c, errors.New("startAt must be within the last 30 days")
		}
	} else if raw.StartAt != "" {
		return c, errors.New("startAt requires initialSync start_from_date")
	}
	return c, nil
}

var once sync.Once

// Register adds connector node types to the workflow registry. Call it once at startup.
func Register() {
	once.Do(func() {
		workflow.Register(workflow.Extension{
			Type: JiraTrigger, Schema: JiraTriggerSchema, Trigger: true, Sample: jiraSample(),
			Validate: func(config map[string]any) error {
				_, err := ParseTrigger(config)
				return err
			},
		})
		registerActions()
		workflow.Register(workflow.Extension{
			Type: schedule.TriggerType, Schema: ScheduleSchema, Trigger: true, Sample: scheduleSample(),
			Validate: func(config map[string]any) error {
				spec, _ := config["cron"].(string)
				zone, _ := config["timeZone"].(string)
				_, _, err := schedule.Parse(spec, zone)
				return err
			},
		})
		workflow.Register(workflow.Extension{Type: webhook.TriggerType, Schema: webhook.Schema, Trigger: true, Sample: webhookSample()})
	})
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
