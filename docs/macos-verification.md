# Verifying herdr-open on macOS (handoff)

This is a checklist for whoever (person or coding agent) sets up and verifies herdr-open on
the Mac that runs the herdr client. The remote side was set up and tested on Linux; the
Mac side and the real SSH `RemoteForward` path have **not** been tested yet. That is
what this checklist is for.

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

For each remote host alias, add to its `Host` block (the remote path is absolute and
uses the remote user's home, normally `/home/ubuntu`):

```sshconfig
  RemoteForward /home/ubuntu/.herdr-open/herdr-open.sock /Users/<you>/.herdr-open/herdr-open.sock
```

Check with a plain SSH session first, outside herdr:

```sh
ssh <host> '~/.local/bin/herdr-open doctor'
# expect: ok: server <mac hostname> (herdr-open <version>) answers
ssh <host> 'echo "hello from $(hostname)" > /tmp/ho-test.txt && ~/.local/bin/herdr-open send /tmp/ho-test.txt'
# expect: TextEdit (or your .txt app) opens ~/Downloads/herdr-open/<remote hostname>/ho-test.txt
```

If `ssh` prints `Warning: remote port forwarding failed for listen path ...`: another
connection already holds the socket (close other sessions to that host), or
`~/.herdr-open` does not exist on the remote host.

If the host is reached through a `ProxyCommand` (for example SSM), `RemoteForward` still
works; it rides on the SSH session, not on the transport.

## 3. The key question: does herdr's own SSH connection forward it?

herdr manages its SSH connections to saved machines (`herdr machine ...`, shared
`ControlMaster`, `ControlPersist 600`). Whether that connection applies `RemoteForward`
from `~/.ssh/config` has not been verified.

1. Close every other SSH session to the host (including ControlMaster sockets you made
   yourself), so only herdr's connection exists.
2. In herdr, select the remote machine and open a pane there.
3. In that remote pane: `herdr-open doctor`.

Also try the plugin route: command palette (or a keybinding, below) →
**herdr-open: check the connection**, then **herdr-open: open a file on my computer**.

Record: does `doctor` answer through herdr's connection alone? Does it survive herdr's
reconnect (sleep the Mac or toggle Wi-Fi, wait for herdr to reconnect, run `doctor`)?

If herdr's connection does **not** forward, record which, then try the fallback: a
dedicated forward-only connection kept alive by launchd, independent of herdr:

```sh
ssh -N -o ExitOnForwardFailure=yes -o ServerAliveInterval=30 <host>
# in another terminal, on the remote host through herdr: herdr-open doctor
```

If that works, it is the recommended setup; report it, and the maintainers will add a
`herdr-open tunnel` launchd helper.

Also look at how herdr runs ssh (`ps -ef | grep '[s]sh '` while a machine is connected,
and any `-F` config file it passes) and record whether it reads `~/.ssh/config`.

## 4. Use it from herdr

Optional keybinding in the Mac's herdr `config.toml` (then `herdr server reload-config`):

```toml
[[keys.command]]
key = "prefix+o"
type = "plugin_action"
command = "hmob-app.herdr-open.send"
description = "open a remote file on my computer"
```

Record whether a keybinding defined on the Mac invokes the action on the selected remote
machine (herdr says plugins advertised by the selected server run there).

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

| Check | Result | Notes |
|---|---|---|
| 1. Mac install + `service status` ping | | |
| 2. plain `ssh` + `doctor` + `send` opens the file | | |
| 3a. herdr's own connection forwards the socket | | |
| 3b. still works after herdr reconnects | | |
| 3c. fallback `ssh -N` connection works (only if 3a fails) | | |
| 3d. how herdr runs ssh / reads `~/.ssh/config` | | |
| 4a. Mac keybinding runs the action on the remote machine | | |
| 4b. popup send | | |
| 4c. yazi `M` (single and multiple files) | | |
| 4d. herdr-file-viewer renders markdown/diffs | | |
| 5. `.command` revealed not run; size limit; no overwrite; quarantine; modes | | |
| 6. yazi SFTP from the Mac | | |
