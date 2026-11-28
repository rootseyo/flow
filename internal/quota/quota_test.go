package quota

import "testing"

func TestFromEnvironment(t *testing.T) {
	t.Setenv("BRIGHTFLOW_LIMIT_CONNECTIONS", "")
	t.Setenv("BRIGHTFLOW_LIMIT_ACTIVE_WORKFLOWS", "")
	t.Setenv("BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS", "")
	if limits, err := FromEnvironment(); err != nil || limits != (Limits{}) {
		t.Fatalf("unset limits must be unlimited: %+v %v", limits, err)
	}
	t.Setenv("BRIGHTFLOW_LIMIT_CONNECTIONS", "10")
	t.Setenv("BRIGHTFLOW_LIMIT_ACTIVE_WORKFLOWS", "0")
	t.Setenv("BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS", "5000")
	if limits, err := FromEnvironment(); err != nil || limits != (Limits{Connections: 10, MonthlyExecutions: 5000}) {
		t.Fatalf("unexpected limits: %+v %v", limits, err)
	}
	for _, bad := range []string{"-1", "ten", "1.5", "100000001"} {
		t.Setenv("BRIGHTFLOW_LIMIT_MONTHLY_EXECUTIONS", bad)
		if _, err := FromEnvironment(); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}
