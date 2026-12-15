package notify

import (
	"strings"
	"testing"
	"time"

	"github.com/BrightNetworks-kr/B-Flow/internal/database/dbsql"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestDigest(t *testing.T) {
	seoul, _ := time.LoadLocation("Asia/Seoul")
	at := pgtype.Timestamptz{Time: time.Date(2026, 12, 15, 1, 2, 0, 0, time.UTC), Valid: true}
	rows := []dbsql.NewFailuresRow{
		{ID: "e1", WorkflowName: "Sync\r\nBcc: x@example.test", ErrorCode: "cel_error", FinishedAt: at, Total: 12},
		{ID: "e2", WorkflowName: "Nightly", FinishedAt: at, Total: 12},
	}
	subject, body := Digest("https://app.example.test", "Team\nOne", seoul, rows)
	if strings.ContainsAny(subject, "\r\n") || subject != "BrightFlow: 실행 12건 실패 / 12 failed runs in Team One" {
		t.Fatalf("subject %q", subject)
	}
	for _, want := range []string{
		"- Sync Bcc: x@example.test · 2026-12-15 10:02 KST · cel_error\n  https://app.example.test/executions/e1\n",
		"- Nightly · 2026-12-15 10:02 KST · failed\n",
		"외 10건 / and 10 more: https://app.example.test/executions",
		"https://app.example.test/members",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "\r") {
		t.Fatal("names must not carry line breaks into the body")
	}
	rows[1].Total = 1
	single, body := Digest("https://app.example.test", "Team", time.UTC, rows[1:])
	if single != "BrightFlow: 실행 1건 실패 / 1 failed run in Team" || strings.Contains(body, "more:") {
		t.Fatalf("single failure: %q\n%s", single, body)
	}
}
