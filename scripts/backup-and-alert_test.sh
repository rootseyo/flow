#!/bin/sh
# Tests backup-and-alert.sh with stand-ins for pg_dump and Resend.
# Needs python3 and curl; sends nothing: sh scripts/backup-and-alert_test.sh
set -u
here=$(cd "$(dirname "$0")" && pwd)
shell=${TEST_SHELL:-sh}
tmp=$(mktemp -d)
server=
trap '[ -n "$server" ] && { kill "$server"; wait "$server"; } 2>/dev/null; rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin" "$tmp/work"
cat > "$tmp/server.py" <<'P'
import http.server, json, os, sys
d = sys.argv[1]
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"]))
        codes = open(d + "/codes").read().split()
        code = int(codes[0]) if codes else 200
        open(d + "/codes", "w").write(" ".join(codes[1:]))
        with open(d + "/requests", "a") as f:
            f.write(json.dumps({"auth": self.headers["Authorization"], "id": self.headers["Idempotency-Key"], "code": code, "mail": json.loads(body)}) + "\n")
        self.send_response(code); self.end_headers(); self.wfile.write(b'{"message":"secret-recipient-detail"}')
    def log_message(self, *a): pass
s = http.server.HTTPServer(("127.0.0.1", 0), H)
open(d + "/port.new", "w").write(str(s.server_port)); os.rename(d + "/port.new", d + "/port")
s.serve_forever()
P
: > "$tmp/codes"
python3 "$tmp/server.py" "$tmp" & server=$!
i=0; while [ ! -f "$tmp/port" ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
printf '#!/bin/sh\n[ -e "%s/hang" ] && exec sleep 30\n[ -e "%s/broken" ] && { echo "pg_dump: error: private detail" >&2; exit 1; }\necho dump\n' "$tmp" "$tmp" > "$tmp/bin/pg_dump"
printf '#!/bin/sh\ncat >/dev/null\n' > "$tmp/bin/pg_restore"
chmod +x "$tmp/bin/pg_dump" "$tmp/bin/pg_restore"
echo re_test_key > "$tmp/key"
env_file() { printf 'OTHER=$(touch %s/executed)\nBRIGHTFLOW_MAIL_FROM=BrightFlow <noreply@example.test>\nBRIGHTFLOW_RESEND_API_KEY_PATH="%s/key"\n%s\n' "$tmp" "$tmp" "$1" > "$tmp/work/.env"; }
unset BRIGHTFLOW_ALERT_EMAIL BRIGHTFLOW_MAIL_FROM BRIGHTFLOW_RESEND_API_KEY_PATH BRIGHTFLOW_BACKUP_DIR
export PATH="$tmp/bin:$PATH" BRIGHTFLOW_BACKUP_LOCAL=1 BRIGHTFLOW_ALERT_RETRY_DELAY=1
export BRIGHTFLOW_ALERT_ENDPOINT="http://127.0.0.1:$(cat "$tmp/port")/emails"

run() { rm -f "$tmp/requests"; (cd "$tmp/work" && "$shell" "$here/backup-and-alert.sh" "$@") > "$tmp/out" 2>&1; code=$?; }
sent() { if [ -f "$tmp/requests" ]; then wc -l < "$tmp/requests" | tr -d ' '; else echo 0; fi; }
mail() { python3 -c 'import json,sys; r=[json.loads(l) for l in open(sys.argv[1])]; print(eval(sys.argv[2]))' "$tmp/requests" "$1"; }
failed=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; cat "$tmp/out" "$tmp/requests" 2>/dev/null; failed=1; fi; }

env_file 'BRIGHTFLOW_ALERT_EMAIL=ops@example.test'
run
check "a good backup sends nothing" '[ $code -eq 0 ] && [ "$(sent)" = 0 ] && ls "$tmp/work/backups" | grep -q "\.dump$"'
dump=$(ls "$tmp/work/backups")

touch "$tmp/broken"; run
check "a failed backup is mailed and still fails" '[ $code -eq 1 ] && [ "$(sent)" = 1 ]'
check "sender, recipient and key come from .env" '[ "$(mail "r[0][\"mail\"][\"from\"], r[0][\"mail\"][\"to\"], r[0][\"auth\"]")" = "('"'BrightFlow <noreply@example.test>', ['ops@example.test'], 'Bearer re_test_key'"')" ]'
check "the email names the newest dump, not the error" 'grep -q "$dump" "$tmp/requests" && ! grep -q "private detail" "$tmp/requests" && grep -q "private detail" "$tmp/out"'
check ".env is not executed" '[ ! -e "$tmp/executed" ]'
check "the log holds no key or address" '! grep -qE "re_test_key|ops@example" "$tmp/out"'

echo "500 429" > "$tmp/codes"; run
check "retries with the same idempotency key" '[ $code -eq 1 ] && [ "$(mail "[x[\"code\"] for x in r], len({x[\"id\"] for x in r})")" = "([500, 429, 200], 1)" ] && grep -q "Alert sent" "$tmp/out"'
echo "500 500 500 500 500 500 500" > "$tmp/codes"; run; : > "$tmp/codes"
check "gives up after six attempts" '[ $code -eq 1 ] && [ "$(sent)" = 6 ] && grep -q "status 500" "$tmp/out"'
endpoint=$BRIGHTFLOW_ALERT_ENDPOINT; BRIGHTFLOW_ALERT_ENDPOINT=http://127.0.0.1:1/; run; BRIGHTFLOW_ALERT_ENDPOINT=$endpoint
check "an unreachable mail service is logged" '[ $code -eq 1 ] && grep -q "Alert not sent" "$tmp/out"'
echo "403" > "$tmp/codes"; run
check "a refused email is logged without details" '[ $code -eq 1 ] && [ "$(sent)" = 1 ] && grep -q "status 403" "$tmp/out" && ! grep -q secret-recipient "$tmp/out"'

env_file ''; run
check "without a recipient the failure is only logged" '[ $code -eq 1 ] && [ "$(sent)" = 0 ] && grep -q "BRIGHTFLOW_ALERT_EMAIL is not set" "$tmp/out"'
env_file 'BRIGHTFLOW_ALERT_EMAIL=ops@example.test'; rm "$tmp/broken"

if command -v timeout >/dev/null 2>&1; then
  touch "$tmp/hang"; export BRIGHTFLOW_BACKUP_TIMEOUT=1; run; unset BRIGHTFLOW_BACKUP_TIMEOUT; rm "$tmp/hang"
  check "a hanging backup is stopped and mailed" '[ $code -eq 124 ] && [ "$(sent)" = 1 ]'
else
  echo "skip a hanging backup is stopped and mailed (no timeout command)"
fi

before=$(ls "$tmp/work/backups"); run --test
check "--test sends one email and makes no backup" '[ $code -eq 0 ] && [ "$(sent)" = 1 ] && [ "$before" = "$(ls "$tmp/work/backups")" ]'
exit $failed
