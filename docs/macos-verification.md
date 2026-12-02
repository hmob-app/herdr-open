# Verifying herdr-open on macOS

This is a checklist for whoever (person or coding agent) sets up and verifies herdr-open on
the Mac that runs the herdr client.

**Status: verified on 2026-12-02** with herdr 0.9.5 and herdr-open 0.1.0, on an Apple
silicon Mac with two Linux hosts (x86_64 and arm64, one reached through an AWS Systems
Manager `ProxyCommand`). The results are in the [report](#report) at the end. Two findings
changed the recommended setup, and the steps below already follow it:

- Forward the socket over a dedicated autossh connection per host, not a `RemoteForward`
  in `~/.ssh/config` (step 2, step 3).
- Bind plugin actions in the remote host's herdr config, not the Mac's (step 4).

## What already exists on each remote host

- herdr plugins: `hmob-app.herdr-open` (this repo), `herdr-file-viewer`
  (smarzban/herdr-file-viewer), `ray.file-explorer` (speardragon/herdr-yazi).
- `~/.local/bin/herdr-open`, `yazi`, `ya`, plus `glow`, `delta`, `bat`, `fd`.
- `~/.herdr-open/` (mode 700): where sshd will create the forwarded socket.
- `/etc/ssh/sshd_config.d/50-herdr-open.conf` with `StreamLocalBindUnlink yes`, so a
  stale socket left by a dropped connection does not block the next one.
- `~/.config/yazi/keymap.toml` binds `M` to `herdr-open send --pause %s`.

Tested on Linux without SSH: plugin popups, `send`/`doctor`, yazi `M`, size limit,
no-overwrite names, refusal of bad headers. The user gives you the SSH host aliases of
the remote hosts; they are in `~/.ssh/config`.

## Rules for the verifier

- Do not change herdr's own settings or agent integrations; only what is listed here.
- `~/.ssh/config` may be generated from a dotfiles repository. If it is, make the change
  there and follow that repository's workflow, rather than editing the generated file.
- Do not print private keys, tokens or full SSH configs into logs or issues.
- Report results with the table at the end. File bugs in `hmob-app/herdr-open`.

## 1. Install the Mac side

```sh
arch=$(uname -m | sed 's/x86_64/amd64/')
cd "$(mktemp -d)"
curl -fsSLO "https://github.com/hmob-app/herdr-open/releases/latest/download/herdr-open-darwin-$arch"
curl -fsSLO https://github.com/hmob-app/herdr-open/releases/latest/download/SHA256SUMS
shasum -a 256 -c --ignore-missing SHA256SUMS          # must print OK
mkdir -p ~/.local/bin && install -m 755 "herdr-open-darwin-$arch" ~/.local/bin/herdr-open
xattr -d com.apple.quarantine ~/.local/bin/herdr-open 2>/dev/null || true
~/.local/bin/herdr-open version
~/.local/bin/herdr-open service install
~/.local/bin/herdr-open service status               # expect "ping: ok"
ls -la ~/.herdr-open/                                # dir 700, socket 600
```

Pass: `service status` ends with `ping: ok`; the log `~/Library/Logs/herdr-open.log`
shows `listening on /Users/<you>/.herdr-open/herdr-open.sock`.

## 2. Forward the socket over SSH

Use one forward-only connection per remote host, kept up by autossh (`brew install
autossh`). The remote path is absolute and uses the remote user's home, normally
`/home/ubuntu`:

```sh
autossh -M 0 -N -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 \
  -o ControlMaster=no -o ControlPath=none \
  -R /home/ubuntu/.herdr-open/herdr-open.sock:/Users/<you>/.herdr-open/herdr-open.sock <host>
```

For a permanent setup, install it as a launchd agent from [forward.plist](forward.plist).
Check from another terminal, with forwarding disabled on that check connection so it does
not take the socket over:

```sh
ssh -o ClearAllForwardings=yes <host> '~/.local/bin/herdr-open doctor'
# expect: ok: server <mac hostname> (herdr-open <version>) answers
ssh -o ClearAllForwardings=yes <host> 'echo "hello from $(hostname)" > /tmp/ho-test.txt && ~/.local/bin/herdr-open send /tmp/ho-test.txt'
# expect: TextEdit (or your .txt app) opens ~/Downloads/herdr-open/<remote hostname>/ho-test.txt
```

If `ssh` prints `Warning: remote port forwarding failed for listen path ...`,
`~/.herdr-open` does not exist on the remote host, or `StreamLocalBindUnlink` is not
`yes`. A `ProxyCommand` (for example SSM) works: the forward rides on the SSH session, not
on the transport.

## 3. Why not a `RemoteForward` in `~/.ssh/config`

herdr runs ssh with `-F <temporary config>`, its own control socket, `ControlMaster=auto`
and `ControlPersist=600`, and the temporary config starts with `Include ~/.ssh/config`.
So a `RemoteForward` in the host's `Host` block does ride herdr's own connection, and herdr
re-applies it when it reconnects (verified by closing herdr's control master: herdr
reconnected within seconds and `doctor` answered).

It is still the wrong place. Every other ssh to that host (an interactive session, `scp`,
`git`, a tunnel) reads the same `Host` block. With `StreamLocalBindUnlink yes`, sshd lets
the newest connection replace the socket; when that connection exits, its listener is gone
and `doctor` reports `connection refused` until herdr reconnects. Without
`StreamLocalBindUnlink`, the newer connection fails to forward instead, and a dropped
connection leaves a stale socket. A dedicated connection avoids both.

A plain `ssh -N` as the dedicated connection is not enough either: after a network drop
it exited (`Connection corrupted`) and did not come back. autossh restarted its ssh within
15 seconds when the ssh process was killed.

## 4. Use it from herdr

Keybindings go in the **remote host's** herdr `config.toml` (then `herdr server
reload-config` on the host). herdr takes custom commands from the server that runs the
panes: bindings in the Mac's config fire only in the Local session, where herdr answers
"plugin action not found". `prefix+o` is herdr's default `open_notification_target`:

```toml
[[keys.command]]
key = "prefix+alt+o"
type = "plugin_action"
command = "hmob-app.herdr-open.send"
description = "open a remote file on my computer"

[[keys.command]]
key = "prefix+alt+d"
type = "plugin_action"
command = "hmob-app.herdr-open.doctor"
description = "herdr-open: check the connection"

# herdr-yazi registers its plugin id as ray.file-explorer.
[[keys.command]]
key = "prefix+alt+e"
type = "plugin_action"
command = "ray.file-explorer.open"
description = "yazi file explorer (M sends to this computer)"
```

On macOS the terminal must send Option as Alt (Ghostty: `macos-option-as-alt = true`).
herdr 0.9.5 has no command palette; plugin actions are reached through keybindings.

Then, on a remote workspace:

- Popup: invoke the action, type a relative path (Tab completes), Enter. The file opens
  on the Mac.
- yazi: invoke **Open file explorer** (herdr-yazi), hover a PDF or image, press `M`.
  It opens in Preview. Select several files with Space, press `M`: all are sent.
- herdr-file-viewer: **Open file viewer**; it only views (no send). Check that markdown
  renders with glow and diffs use delta.

## 5. Safety checks

On the remote host, then look on the Mac:

```sh
printf '#!/bin/sh\necho pwned > /tmp/pwned\n' > /tmp/evil.command
herdr-open send /tmp/evil.command      # expect: "revealed", note "not opened..."
head -c 600000000 /dev/zero > /tmp/big.bin && herdr-open send /tmp/big.bin   # expect: refused, limit
herdr-open send /tmp/ho-test.txt       # twice: second is "ho-test (1).txt"
printf 'print(1)\n' > /tmp/t.py && herdr-open send /tmp/t.py   # expect: "revealed", not run
rm /tmp/evil.command /tmp/big.bin /tmp/t.py
```

On the Mac: Finder shows `evil.command` and `t.py` selected and nothing ran (`/tmp/pwned` absent);
`xattr -p com.apple.quarantine ~/Downloads/herdr-open/<host>/ho-test.txt` prints a value;
files are mode 600, directories 700.

## 6. Also compare: yazi SFTP on the Mac (no remote setup)

Yazi on the Mac can browse a remote host over its built-in SFTP client and open files
locally. It does not read `~/.ssh/config` (no `ProxyCommand`, no `HostKeyAlias`), so it
only reaches hosts with a direct SSH port; for others, forward one first
(`ssh -N -L 2222:localhost:22 <host>`, then `host = "127.0.0.1"`, `port = 2222`).

```sh
brew install yazi
mkdir -p ~/.config/yazi
cat >> ~/.config/yazi/vfs.toml <<'EOF'
[sftp.box]
host = "<host name or 127.0.0.1>"
user = "ubuntu"
port = 22
EOF
yazi sftp://box
```

Record: does it connect with the SSH agent, how fast is browsing a large directory,
does Enter on a PDF download and open it in Preview?

## Report

Verified 2026-12-02: herdr 0.9.5, herdr-open 0.1.0, macOS on Apple silicon, Ghostty;
two Linux hosts (x86_64 through an SSM `ProxyCommand`, arm64 direct).

| Check | Result | Notes |
|---|---|---|
| 1. Mac install + `service status` ping | pass | checksum OK; dir 700, socket 600 |
| 2. dedicated forward + `doctor` + `send` opens the file | pass | both hosts, including through SSM; TextEdit opened the file |
| 3a. herdr's own connection forwards the socket | yes, but not recommended | herdr's config includes `~/.ssh/config`; any other ssh to the host then takes the socket over and leaves it dead on exit (step 3) |
| 3b. still works after herdr reconnects | pass | herdr re-applied the forward after its control master was closed; the dedicated autossh connection came back within 15 s after its ssh was killed |
| 3c. dedicated forward-only connection | pass, recommended | plain `ssh -N` did not survive a network drop; use autossh under launchd |
| 3d. how herdr runs ssh / reads `~/.ssh/config` | `-F` temp config with `Include ~/.ssh/config`, own `-S` ControlPath, `ControlPersist=600` | |
| 4a. Mac keybinding runs the action on the remote machine | no | custom commands come from the server running the panes; put them in the host's config (step 4) |
| 4b. popup send | pass | Tab completion works |
| 4c. yazi `M` (single and multiple files) | pass | PDF, image and `.mp4` opened (Preview, QuickTime) |
| 4d. herdr-file-viewer renders markdown/diffs | pass | view only |
| 5. `.command` revealed not run; size limit; no overwrite; quarantine; modes | pass | `.command` and `.py` revealed, nothing ran; 600 MB refused; `ho-test (1).txt`; U+202E name became `a_txt.exe`; quarantine set; files 600, dirs 700 |
| 6. yazi SFTP from the Mac | not tested | |
