package accounts

import (
	"bytes"
	"mime"
	"net/mail"
	"strings"
	"testing"
)

func TestLongSubjectIsFolded(t *testing.T) {
	from, to := &mail.Address{Address: "from@example.test"}, &mail.Address{Address: "to@example.test"}
	for _, subject := range []string{"BrightFlow: 승인 요청 / Approval needed: " + strings.Repeat("가", 200), "Reset", "한글"} {
		data := message(from, to, subject, "body")
		for line := range bytes.SplitSeq(data, []byte("\r\n")) {
			if len(line) > 100 {
				t.Fatalf("line of %d bytes: %s", len(line), line)
			}
		}
		parsed, err := mail.ReadMessage(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject")); err != nil || got != subject {
			t.Fatalf("subject %q %v", got, err)
		}
	}
}
