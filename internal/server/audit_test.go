package server

import (
	"testing"
	"time"
)

func TestAuditCursorAndLikeEscape(t *testing.T) {
	now := time.Date(2027, 1, 2, 4, 5, 6, 789012345, time.UTC)
	id := "123e4567-e89b-12d3-a456-426614174000"
	cursor := encodeAuditCursor(now, id)
	gotTime, gotID, ok := decodeAuditCursor(cursor)
	if !ok || !gotTime.Equal(now) || gotID != id {
		t.Fatalf("round-trip failed: time=%v id=%q ok=%v", gotTime, gotID, ok)
	}
	for _, bad := range []string{"", "not-base64!", "YWJj", "MjAyNy0wMS0wMlQwNDowNTowNlp8bm90LWEtdXVpZA"} {
		if _, _, ok := decodeAuditCursor(bad); ok {
			t.Fatalf("expected invalid cursor for %q", bad)
		}
	}
	if got := escapeLike(`a_b%c\d`); got != `a\_b\%c\\d` {
		t.Fatalf("unexpected escaped string: %q", got)
	}
}
