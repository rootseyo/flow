#!/bin/bash
# Tests pull-backup.sh on a Mac against a local directory instead of a server.
# Touches neither the keychain nor the network: bash scripts/pull-backup_test.sh
set -u
here=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/server/backups" "$tmp/dest"
OPENSSL=${BRIGHTFLOW_BACKUP_OPENSSL:-/opt/homebrew/bin/openssl}
cat > "$tmp/ssh" <<S
#!/bin/bash
[ -e "$tmp/offline" ] && { echo "Operation timed out" >&2; exit 255; }
export PATH="$(dirname "$OPENSSL"):\$PATH"; cd "$tmp/server"
sha256sum() { shasum -a 256 "\$@"; }
command="\${*: -1}"
if [ -e "$tmp/cut" ] && [[ "\$command" == openssl* ]]; then eval "\$command" | head -c 3000; exit 0; fi
eval "\$command"
S
printf '#!/bin/bash\necho notified >> "%s/notices"\n' "$tmp" > "$tmp/notify"
chmod +x "$tmp/ssh" "$tmp/notify"
export BRIGHTFLOW_BACKUP_SSH="$tmp/ssh" BRIGHTFLOW_BACKUP_NOTIFY="$tmp/notify" BRIGHTFLOW_BACKUP_KEY_FILE="$tmp/key" \
  BRIGHTFLOW_BACKUP_CONFIG="$tmp/config" BRIGHTFLOW_BACKUP_DEST="$tmp/dest" BRIGHTFLOW_BACKUP_REMOTE_DIR=backups
run() { bash "$here/pull-backup.sh" "$@" > "$tmp/out" 2>&1; }
failed=0
check() { if eval "$2"; then echo "ok   $1"; else echo "FAIL $1"; cat "$tmp/out"; failed=1; fi; }
stamp() { date -u -v-"$1" +brightflow-%Y%m%dT%H%M%SZ.dump; }
notices() { cat "$tmp/notices" 2>/dev/null | wc -l | tr -d ' '; }

new=$(stamp 1H); expired=$(stamp 15d); edge=$(stamp 13d)
for f in "$new" "$expired" "$edge"; do head -c 700000 /dev/urandom > "$tmp/server/backups/$f"; done
echo x > "$tmp/server/backups/env.20261126"

run; check "refuses to run without a key" 'grep -q "no backup key" "$tmp/out"'
run setup; check "setup creates a key" '[ -s "$tmp/key" ] && [ -s "$tmp/config/backup-cert.pem" ]'
before=$(shasum "$tmp/key"); run setup; code=$?
check "setup never replaces a key" '[ $code -ne 0 ] && [ "$before" = "$(shasum "$tmp/key")" ]'

touch "$tmp/cut"; run; code=$?; rm "$tmp/cut"
check "a cut-off copy is not kept" '[ $code -ne 0 ] && ! ls -A "$tmp/dest" | grep -qE "cms|partial"'
rm -f "$tmp/dest/.warned" "$tmp/notices"

run; code=$?
check "copies current dumps only" '[ $code -eq 0 ] && [ "$(ls "$tmp/dest")" = "$(printf "%s.cms\n%s.cms" "$edge" "$new")" ]'
check "copies are private and not plain" '[ "$(stat -f %Lp "$tmp/dest/$new.cms")" = 600 ] && ! cmp -s "$tmp/dest/$new.cms" "$tmp/server/backups/$new"'
check "no warning while current" '[ "$(notices)" = 0 ]'
run; check "a second run copies nothing" '! grep -q copied "$tmp/out"'

run decrypt "$tmp/dest/$new.cms" "$tmp/plain"
check "decrypts to the original" 'cmp -s "$tmp/plain" "$tmp/server/backups/$new"'
cp "$tmp/dest/$new.cms" "$tmp/bad"; printf 'XXXX' | dd of="$tmp/bad" bs=1 seek=400000 conv=notrunc 2>/dev/null
run decrypt "$tmp/bad" "$tmp/badplain"; code=$?
check "rejects a changed copy" '[ $code -ne 0 ] && [ ! -e "$tmp/badplain" ]'

touch "$tmp/offline"; mv "$tmp/dest/$new.cms" "$tmp/dest/$expired.cms"
run; code=$?
check "offline: reports, still deletes expired copies" '[ $code -ne 0 ] && [ "$(ls "$tmp/dest")" = "$edge.cms" ]'
run; check "warns once a day when copies are old" '[ "$(notices)" = 1 ]'
check "the server is unchanged" '[ "$(ls "$tmp/server/backups" | wc -l | tr -d " ")" = 4 ]'
exit $failed
