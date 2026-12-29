# herdr-open

Open a file that lives on a remote host on the computer you are sitting at.

You run [herdr](https://herdr.dev) on your laptop and connect to a remote machine over
SSH. An agent there writes `report.pdf`; you want it in Preview, not as bytes in a
terminal. `herdr-open send report.pdf` on the remote host copies the file back through
your existing SSH connection, saves it under `~/Downloads/herdr-open/<host>/`, and opens
it with the default app.

No new port, no file server, no extra login: the transfer runs over a unix socket that
SSH forwards (`RemoteForward`), so only your user on that host (and root) can reach your
computer, and only while you are connected.

```
 your computer                                  remote host
 ┌──────────────────────────┐                 ┌───────────────────────────┐
 │ herdr-open serve         │   SSH           │ herdr-open send FILE      │
 │  ~/.herdr-open/*.sock ◄──┼─RemoteForward───┼─ ~/.herdr-open/*.sock     │
 │  → ~/Downloads/herdr-open│                 │ (herdr plugin, yazi key M)│
 │  → open / open -R        │                 │                           │
 └──────────────────────────┘                 └───────────────────────────┘
```

## Install

### Your computer (macOS)

```sh
# Apple silicon; use herdr-open-darwin-amd64 on Intel
curl -fsSLO https://github.com/hmob-app/herdr-open/releases/latest/download/herdr-open-darwin-arm64
curl -fsSLO https://github.com/hmob-app/herdr-open/releases/latest/download/SHA256SUMS
shasum -a 256 -c --ignore-missing SHA256SUMS
install -m 755 herdr-open-darwin-arm64 ~/.local/bin/herdr-open
herdr-open service install        # launchd agent, starts at login; log: ~/Library/Logs/herdr-open.log
```

Or build it: `go install github.com/hmob-app/herdr-open@latest`.

Then forward the socket to each remote host over **its own SSH connection**, kept up by
[autossh](https://www.harding.motd.ca/autossh/) (`brew install autossh`). Both paths must be
absolute; the local one is where `herdr-open serve` listens:

```sh
autossh -M 0 -N -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 \
  -o ControlMaster=no -o ControlPath=none \
  -R /home/me/.herdr-open/herdr-open.sock:/Users/me/.herdr-open/herdr-open.sock build-box
```

Run it as a launchd agent so it starts at login and comes back after sleep or a network
drop; [docs/forward.plist](docs/forward.plist) is a template. It works through a
`ProxyCommand` (for example AWS Systems Manager) as well.

Do **not** put the `RemoteForward` in the `Host` block of `~/.ssh/config`. herdr's own
connection would pick it up (herdr runs ssh with a config that includes yours), but so
does every other ssh, scp or git command to that host. With `StreamLocalBindUnlink yes`
(below) each of them takes the socket over, and when it exits the socket is gone until
herdr reconnects. A plain `ssh -N` without autossh does not come back after a network drop.

### The remote host

```sh
mkdir -m 700 -p ~/.herdr-open                 # sshd creates the socket, not its directory
herdr plugin install hmob-app/herdr-open      # herdr actions (popup send, doctor)
# herdr-open itself on PATH, for the shell and yazi (linux-amd64 or linux-arm64):
cd "$(mktemp -d)" && a=$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
curl -fsSLO "https://github.com/hmob-app/herdr-open/releases/latest/download/herdr-open-linux-$a"
curl -fsSLO https://github.com/hmob-app/herdr-open/releases/latest/download/SHA256SUMS
sha256sum -c --ignore-missing SHA256SUMS && install -m 755 "herdr-open-linux-$a" ~/.local/bin/herdr-open
```

When SSH disconnects, sshd leaves the socket file behind and the next connection cannot
forward over it. Tell sshd to replace it (needs root, once per host):

```sh
echo 'StreamLocalBindUnlink yes' | sudo tee /etc/ssh/sshd_config.d/50-herdr-open.conf
sudo sshd -t && sudo systemctl reload ssh     # or: sudo systemctl reload sshd
```

Check from the remote host: `herdr-open doctor`.

## Use

On the remote host:

| How | What |
|---|---|
| `herdr-open send FILE...` | save and open on your computer |
| `herdr-open send --reveal FILE` | save and show in Finder |
| `herdr-open send --save FILE` | save only |
| herdr action **herdr-open: open a file on my computer** | popup asking for a path (Tab completes), relative to the focused pane |
| herdr action **herdr-open: check the connection** | `herdr-open doctor` in a popup |
| yazi, key `M` | send the hovered/selected files; add [`yazi/keymap.toml`](yazi/keymap.toml) to `~/.config/yazi/keymap.toml` |

On an interactive terminal, each send shows its transfer progress on stderr: a bar while
bytes go out, then a waiting line until the computer replies. Redirected output stays
quiet, so scripts see the same stdout and stderr as before.

Bind the actions to keys in the **remote host's** herdr `config.toml`. herdr takes custom
commands from the server that runs the panes, so bindings in your computer's config only
fire in its Local session, where herdr answers "plugin action not found". `prefix+o` is
herdr's default `open_notification_target`, hence `prefix+alt+<key>`:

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
```

Then `herdr server reload-config` on the host. On macOS the terminal must send Option as
Alt (Ghostty: `macos-option-as-alt = true`).

A walkthrough with yazi and herdr-file-viewer:
[Open a cloud host's files on your Mac from herdr](https://hmob.app/blog/open-remote-files-on-your-mac/).

## Safety

The remote host can only hand your computer files; it cannot read anything back, list
your files or run commands. Still, a compromised remote host could send files, so the
receiving side:

- saves under `~/Downloads/herdr-open/<host>/` only. Names are reduced to one path
  component (no `..`, no separators, no leading dot) and an existing file is never
  overwritten (`name (1).ext`).
- marks every file with `com.apple.quarantine`, as a browser download, so Gatekeeper
  asks before anything in it runs.
- opens directly only documents, images and media (`.pdf`, `.md`, `.txt`, `.png`,
  `.mov`, `.docx`, ...). Everything else, scripts, installers, archives, HTML, source code
  and unknown types, is revealed in Finder instead: an allowlist fails safe where a list of
  dangerous types never ends.
- strips control and invisible characters (such as U+202E, which can make `exe` read as
  `pdf`) from names.
- refuses files over `--max-mb` (512 MiB by default), and stalled transfers after 60 s.
- listens on a socket in a `0700` directory, mode `0600`. sshd creates the remote end with
  mode `0600` too (its default `StreamLocalBindMask 0177`).

`herdr-open serve --no-open` saves without opening anything.

## How it relates to other tools

- Browsing remote files inside herdr: use a file-manager plugin such as
  [herdr-yazi](https://github.com/speardragon/herdr-yazi) or
  [herdr-file-viewer](https://github.com/smarzban/herdr-file-viewer) on the remote host;
  herdr-open adds the "open it here" step.
- [Yazi's SFTP VFS](https://yazi-rs.github.io/docs/configuration/vfs) running on your
  computer browses a remote host directly and opens files locally, with no remote setup;
  it connects on its own (no `~/.ssh/config` `ProxyCommand`), so it suits hosts you can
  reach directly.
- [opener](https://github.com/superbrothers/opener) uses the same `RemoteForward` idea
  for URLs.

## Protocol

One connection per file. The client writes one JSON line
(`{"v":1,"action":"open","name":"report.pdf","size":1234,"host":"build-box"}`, at most
8 KiB), then exactly `size` bytes. The server answers with one JSON line
(`{"ok":true,"action":"opened","path":"..."}` or `{"ok":false,"error":"..."}`).
`{"v":1,"action":"ping"}` checks the connection.

## Development

```sh
go test -race ./...
GOOS=darwin GOARCH=arm64 go vet ./...
```

Releases: bump `version` in `herdr-plugin.toml`, tag `v<version>`; the Release workflow
builds the four binaries and `SHA256SUMS` that the plugin's build step downloads.

## License

MIT
