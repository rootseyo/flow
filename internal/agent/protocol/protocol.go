// Package protocol defines the wire format shared by the master and native agent.
package protocol

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	Prefix      = "/api/agent/v1"
	NamePattern = "^[a-z][a-z0-9-]{0,62}$"

	// MaxCommand bounds a remote shell command in bytes.
	MaxCommand = 4096
	// MaxOutput bounds the combined standard output and error an agent reports.
	// Agents keep the end of longer output, where failures usually appear.
	MaxOutput = 16 << 10

	// CommandsHeader is sent with the value "enabled" by agents whose host
	// operator allowed remote shell commands.
	CommandsHeader = "X-BrightFlow-Agent-Commands"
	VersionHeader  = "X-BrightFlow-Agent-Version"
)

var ValidName = regexp.MustCompile(NamePattern).MatchString

var validVersion = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,64}$`).MatchString

// Version returns the reported agent version, or "" if it is not well formed.
func Version(value string) string {
	if validVersion(value) {
		return value
	}
	return ""
}

// ValidCommand reports whether a shell command may be sent to an agent.
func ValidCommand(command string) bool {
	return strings.TrimSpace(command) != "" && len(command) <= MaxCommand &&
		utf8.ValidString(command) && !strings.ContainsRune(command, 0)
}

// Assignment carries either a named task or a shell command.
type Assignment struct {
	ID      string `json:"id"`
	Task    string `json:"task,omitempty"`
	Command string `json:"command,omitempty"`
	Lease   string `json:"lease"`
	// Label is the label a workflow step targeted, if any.
	Label string `json:"label,omitempty"`
	// Approval is the administrator's signed approval of a command.
	Approval json.RawMessage `json:"approval,omitempty"`
}

// Progress answers an agent's progress report.
type Progress struct {
	Cancel bool `json:"cancel"`
}

// Completion reports a finished job, or with Result nil, the output so far of
// a running one. Result -4 means the job was cancelled.
type Completion struct {
	ID     string `json:"id"`
	Lease  string `json:"lease"`
	Result *int32 `json:"result"`
	Output string `json:"output,omitempty"`
}

// CleanOutput makes captured output valid UTF-8 text without NUL or other
// control characters except tab and newlines, keeping at most MaxOutput bytes
// from the end.
func CleanOutput(raw []byte) string {
	text := strings.ToValidUTF8(string(raw), "�")
	text = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || r == '\r' || (r >= 0x20 && r != 0x7f) {
			return r
		}
		return -1
	}, text)
	if len(text) <= MaxOutput {
		return text
	}
	cut := len(text) - MaxOutput
	for cut < len(text) && !utf8.RuneStart(text[cut]) {
		cut++
	}
	return text[cut:]
}
