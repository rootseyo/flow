package approval_test

import (
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval/approvaltest"
)

func TestVerifyApprovals(t *testing.T) {
	const origin = "https://flow.example"
	key, other := approvaltest.NewKey(), approvaltest.NewKey()
	signer, _ := approval.ParseSigner(key.Signer())
	stranger, _ := approval.ParseSigner(other.Signer())
	now := time.Now()
	run := approval.Payload{Version: 1, Type: approval.TypeRun, ID: "run-1", Expires: now.Add(5 * time.Minute),
		Steps: []approval.Step{{Agent: "mac", Command: "ls"}}}
	signed := key.Sign(origin, run)

	payload, index, err := approval.Verify(signed, origin, []approval.Signer{stranger, signer})
	if err != nil || index != 1 {
		t.Fatalf("valid approval rejected: %v %d", err, index)
	}
	if !payload.Covers("run-1", "mac", nil, "ls", now) {
		t.Fatal("approval should cover its run")
	}
	for name, covers := range map[string]bool{
		"other run":     payload.Covers("run-2", "mac", nil, "ls", now),
		"other agent":   payload.Covers("run-1", "win", nil, "ls", now),
		"other command": payload.Covers("run-1", "mac", nil, "ls; id", now),
		"expired":       payload.Covers("run-1", "mac", nil, "ls", now.Add(6*time.Minute)),
	} {
		if covers {
			t.Fatalf("approval covered %s", name)
		}
	}
	if _, _, err := approval.Verify(signed, origin, []approval.Signer{stranger}); err != approval.ErrSignature {
		t.Fatalf("untrusted signer accepted: %v", err)
	}
	if _, _, err := approval.Verify(signed, "https://evil.example", []approval.Signer{signer}); err == nil {
		t.Fatal("approval for another origin accepted")
	}
	tampered := signed
	tampered.Payload = `{"v":1,"type":"run","id":"run-1","expires":"2099-01-01T00:00:00Z","steps":[{"agent":"mac","command":"rm -rf /"}]}`
	if _, _, err := approval.Verify(tampered, origin, []approval.Signer{signer}); err == nil {
		t.Fatal("tampered payload accepted")
	}
	// Without user verification (flags UP only) the assertion is refused.
	if _, _, err := approval.Verify(key.SignRaw(origin, signed.Payload, 0x01), origin, []approval.Signer{signer}); err == nil {
		t.Fatal("approval without user verification accepted")
	}
	// Console approvals may not outlive the maximum lifetime.
	long := run
	long.Expires = now.Add(time.Hour)
	if payload, _, err := approval.Verify(key.Sign(origin, long), origin, []approval.Signer{signer}); err != nil || payload.Covers("run-1", "mac", nil, "ls", now) {
		t.Fatalf("long-lived approval: %v", err)
	}
	// Workflow approvals cover steps by agent or label, repeatedly.
	workflow := approval.Payload{Version: 1, Type: approval.TypeWorkflow,
		Steps: []approval.Step{{Label: "build", Command: "make"}, {Agent: "mac", Command: "ls"}}}
	payload, _, err = approval.Verify(key.Sign(origin, workflow), origin, []approval.Signer{signer})
	if err != nil || !payload.Covers("", "linux-1", []string{"build"}, "make", now) || payload.Covers("", "linux-1", nil, "make", now) {
		t.Fatalf("workflow approval: %v", err)
	}
	if _, err := approval.ParseSigner("bm90IGEga2V5"); err == nil {
		t.Fatal("invalid signer accepted")
	}
}
