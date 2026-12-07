#!/bin/sh
# Installs the BrightFlow agent as a service.
#   Linux: a systemd service running as the brightflow-agent system user (run with sudo).
#   macOS: a launchd agent running as the current user. Run without sudo; with
#          sudo it installs for the user who ran sudo.
# Usage: install.sh --url https://master --name NAME --code CODE [--allow-commands] [--signer KEY]... [--dir DIR]
#        install.sh --uninstall [--dir DIR]
# --code is the one-time install code from the Agents page. The agent creates
# an Ed25519 key on this host and registers its public key with the code; the
# private key never leaves the host. --signer pins a passkey that may approve
# remote commands. --token TOKEN installs with a credential made earlier
# (static registries) instead.
# --dir puts the binary, configuration, working directory and (on macOS) the log
# in one absolute directory instead of the platform defaults.
set -eu

url="" name="" token="" code="" dir="" signers="" allow=false uninstall=false
while [ $# -gt 0 ]; do
    case "$1" in
        --url) url=${2:-}; shift 2 ;;
        --name) name=${2:-}; shift 2 ;;
        --token) token=${2:-}; shift 2 ;;
        --code) code=${2:-}; shift 2 ;;
        --dir) dir=${2:-}; shift 2 ;;
        --signer)
            printf '%s' "${2:-}" | grep -Eq '^[A-Za-z0-9+/_=-]{40,2000}$' || { echo "Invalid --signer" >&2; exit 2; }
            signers="$signers --signer ${2}"; shift 2 ;;
        --allow-commands) allow=true; shift ;;
        --uninstall) uninstall=true; shift ;;
        *) echo "Unknown option: $1" >&2; exit 2 ;;
    esac
done

fail() { echo "BrightFlow agent: $*" >&2; exit 1; }

if [ -n "$dir" ]; then
    # The path goes into JSON, a plist and a systemd unit: keep it plain.
    printf '%s' "$dir" | grep -Eq '^/[A-Za-z0-9._/-]+$' ||
        fail "--dir must be an absolute path of letters, digits, dots, hyphens, underscores and slashes"
    dir=${dir%/}
fi

case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "this installer supports Linux and macOS" ;;
esac
case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) fail "unsupported processor $(uname -m)" ;;
esac

if [ "$os" = linux ]; then
    [ "$(id -u)" -eq 0 ] || fail "run the installer with sudo"
    command -v systemctl >/dev/null 2>&1 || fail "systemd is required; run the agent in the foreground instead"
    service=brightflow-agent
    binary=/usr/local/bin/brightflow-agent
    config_dir=/etc/brightflow-agent
    work_dir=/var/lib/brightflow-agent
    if [ -n "$dir" ]; then
        binary=$dir/brightflow-agent config_dir=$dir work_dir=$dir/work
    fi
    unit=/etc/systemd/system/$service.service
else
    # The agent runs as a user. Under sudo, install for the user who ran it.
    owner=$(id -un)
    home=$HOME
    if [ "$(id -u)" -eq 0 ]; then
        [ -n "${SUDO_USER:-}" ] && [ "$SUDO_USER" != root ] ||
            fail "run the installer as the user the agent should run as, without sudo"
        owner=$SUDO_USER
        home=$(dscl . -read "/Users/$owner" NFSHomeDirectory 2>/dev/null | awk '{ print $2 }')
        [ -d "$home" ] || fail "could not find the home folder of $owner"
    fi
    label=kr.brightnetworks.brightflow-agent
    support="$home/Library/Application Support/BrightFlow Agent"
    log="$home/Library/Logs/BrightFlow Agent.log"
    if [ -n "$dir" ]; then
        support=$dir log=$dir/agent.log
    fi
    binary="$support/brightflow-agent"
    config_dir=$support
    work_dir="$support/work"
    plist="$home/Library/LaunchAgents/$label.plist"
    domain="gui/$(id -u "$owner")"
fi
config="$config_dir/agent.json"

stop_service() {
    if [ "$os" = linux ]; then
        systemctl disable --now "$service" >/dev/null 2>&1 || true
    else
        launchctl bootout "$domain" "$plist" >/dev/null 2>&1 || true
    fi
}

if [ "$uninstall" = true ]; then
    stop_service
    if [ "$os" = linux ]; then
        rm -f "$unit" "$binary" "$config" "$config_dir/agent.key"
        [ -n "$dir" ] || rm -rf "$config_dir"
        systemctl daemon-reload
        echo "Removed the BrightFlow agent. The $work_dir directory and the brightflow-agent user were kept."
    else
        rm -f "$plist" "$binary" "$config" "$config_dir/agent.key"
        echo "Removed the BrightFlow agent. The $work_dir directory was kept."
    fi
    exit 0
fi

printf '%s' "$url" | grep -Eq '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?$' || fail "--url must be an HTTPS origin"
printf '%s' "$name" | grep -Eq '^[a-z][a-z0-9-]{0,62}$' || fail "--name is not a valid agent name"
if [ -n "$code" ]; then
    [ -z "$token" ] || fail "pass either --code or --token"
    printf '%s' "$code" | grep -Eq '^[0-9a-f]{64}$' || fail "--code must be the 64-character code from the install command on the Agents page"
    secret=$code
else
    printf '%s' "$token" | grep -Eq '^[0-9a-f]{64}$' || fail "--token must be the 64-character token shown when the agent was registered"
    secret=$token
fi
command -v curl >/dev/null 2>&1 || fail "curl is required"

file="brightflow-agent-$os-$arch"
umask 077
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
# Keep the token out of the process list: curl reads the headers from a file.
printf 'Authorization: Bearer %s\nX-BrightFlow-Agent: %s\n' "$secret" "$name" > "$tmp/headers"
fetch() {
    curl -fsS --proto '=https' --tlsv1.2 -H "@$tmp/headers" -o "$2" "$url/api/agent/v1/download/$1" ||
        fail "could not download $1 from $url; the code is used once and expires after an hour, so create a new install command on the Agents page"
}
echo "Downloading $file from $url"
fetch "$file" "$tmp/$file"
fetch SHA256SUMS "$tmp/SHA256SUMS"
expected=$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")
if command -v sha256sum >/dev/null 2>&1; then
    actual=$(sha256sum "$tmp/$file" | awk '{ print $1 }')
else
    actual=$(shasum -a 256 "$tmp/$file" | awk '{ print $1 }')
fi
[ -n "$expected" ] && [ "$expected" = "$actual" ] || fail "checksum verification failed"
chmod 0755 "$tmp/$file"

if [ -n "$code" ]; then
    # The agent makes its key here and registers the public key with the code.
    printf '%s' "$code" > "$tmp/code"
    allow_flag=""
    [ "$allow" = true ] && allow_flag="--allow-commands"
    # shellcheck disable=SC2086 # signers holds validated --signer pairs.
    "$tmp/$file" enroll --url "$url" --name "$name" --code-file "$tmp/code" \
        --config-out "$tmp/agent.json" --key-out "$tmp/agent.key" --key-path "$config_dir/agent.key" \
        --work-dir "$work_dir" $allow_flag $signers || fail "enrollment failed"
    [ "$allow" = false ] || [ -n "$signers" ] ||
        echo "No command signers were given: the agent will refuse remote commands until reinstalled with a passkey signer."
else
    cat > "$tmp/agent.json" <<JSON
{
  "name": "$name",
  "masterUrl": "$url",
  "token": "$token",
  "allowCommands": $allow,
  "workDir": "$work_dir"
}
JSON
fi

stop_service
mkdir -p "$config_dir" "$(dirname "$binary")"

if [ "$os" = linux ]; then
    if ! id brightflow-agent >/dev/null 2>&1; then
        useradd --system --home-dir "$work_dir" --shell "$(command -v nologin || echo /bin/false)" brightflow-agent
    fi
    install -d -m 0750 -o brightflow-agent -g brightflow-agent "$work_dir"
    install -m 0755 "$tmp/$file" "$binary"
    install -d -m 0750 -o root -g brightflow-agent "$config_dir"
    install -m 0640 -o root -g brightflow-agent "$tmp/agent.json" "$config"
    [ ! -f "$tmp/agent.key" ] || install -m 0640 -o root -g brightflow-agent "$tmp/agent.key" "$config_dir/agent.key"
    cat > "$unit" <<UNIT
[Unit]
Description=BrightFlow Agent
Wants=network-online.target
After=network-online.target

[Service]
User=brightflow-agent
Group=brightflow-agent
ExecStart=$binary $config
WorkingDirectory=$work_dir
Restart=on-failure
RestartSec=10
RestartPreventExitStatus=3
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
UNIT
    chmod 0644 "$unit"
    systemctl daemon-reload
    systemctl enable --now "$service" >/dev/null
    echo "Installed the BrightFlow agent \"$name\" as the systemd service $service."
    echo "Logs: journalctl -u $service"
else
    mkdir -p "$work_dir" "$home/Library/LaunchAgents" "$home/Library/Logs"
    chmod 700 "$config_dir"
    install -m 0755 "$tmp/$file" "$binary"
    install -m 0600 "$tmp/agent.json" "$config"
    [ ! -f "$tmp/agent.key" ] || install -m 0600 "$tmp/agent.key" "$config_dir/agent.key"
    cat > "$plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>$label</string>
  <key>ProgramArguments</key>
  <array><string>$binary</string><string>$config</string></array>
  <key>WorkingDirectory</key><string>$work_dir</string>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
  <key>ThrottleInterval</key><integer>30</integer>
  <key>StandardErrorPath</key><string>$log</string>
</dict>
</plist>
PLIST
    chmod 0644 "$plist"
    if [ "$(id -u)" -eq 0 ]; then
        group=$(id -gn "$owner")
        chown -R "$owner:$group" "$support"
        chown "$owner:$group" "$home/Library/LaunchAgents" "$home/Library/Logs" "$plist"
    fi
    launchctl bootstrap "$domain" "$plist"
    echo "Installed the BrightFlow agent \"$name\" as the launchd agent $label for $owner."
    echo "It runs while $owner is logged in. Files: $support"
    echo "Logs: $log"
fi
if [ "$allow" = true ]; then
    echo "Remote commands are allowed when a pinned passkey approved them."
else
    echo "Remote commands are not allowed. Reinstall with --allow-commands to permit them."
fi
