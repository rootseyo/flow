// Package protocol defines the wire format shared by the master and native agent.
package protocol

import "regexp"

const (
	Prefix      = "/api/agent/v1"
	NamePattern = "^[a-z][a-z0-9-]{0,62}$"
)

var ValidName = regexp.MustCompile(NamePattern).MatchString

type Assignment struct {
	ID    string `json:"id"`
	Task  string `json:"task"`
	Lease string `json:"lease"`
}

type Completion struct {
	ID     string `json:"id"`
	Lease  string `json:"lease"`
	Result *int32 `json:"result"`
}
