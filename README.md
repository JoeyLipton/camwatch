# camwatch

[![CI](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JoeyLipton/camwatch?sort=semver)](https://github.com/JoeyLipton/camwatch/releases/latest)
[![License: MIT](https://img.shields.io/github/license/JoeyLipton/camwatch)](LICENSE)

Know when your camera or microphone is on, and which program is using it.

Phones and macOS put a dot on the screen while the camera or microphone is
live. Linux window managers show nothing. camwatch puts that light in your
status bar, names the process behind it, and tells you the moment anything
starts or stops listening.

It's a single static binary with no dependencies. It was built for i3 with
i3blocks, works with any bar that can run a command, and never opens the
camera or microphone itself.

![A browser joins a call: a red camera and an orange microphone light up in i3bar with the process name, and two notifications say so. When the call ends, both go away.](docs/demo.gif)

<sub>A browser joins a call: the camera and microphone light up in i3bar,
named, and dunst says so. When the call ends, both go away. Real
recordings, made by <code>scripts/screenshots.sh</code>.</sub>

<p>
  <img src="docs/menu.png" alt="camwatch menu: who is using the camera and the microphone" width="49%">
  <img src="docs/menu-details.png" alt="One user's details, with the option to terminate it" width="49%">
</p>

## Features

- **A light in your bar.** Invisible while nothing is live; a red camera
  and an orange microphone, each with the process name, the moment that
  changes.
- **Notifications** when a program starts or stops using the camera or
  microphone.
- **A menu** (rofi) showing who is using what, the executable and command
  line, and a terminate option behind a confirmation.
- **Sees through PipeWire.** Programs that reach the camera or microphone
  through PipeWire show up under their own name, not as "pipewire".
  Recording what your speakers play doesn't count as using the microphone.
- **Names you can trust.** Names come from the kernel wherever possible,
  not from what a program says about itself. Self-reported names are
  marked as such. A process camwatch can't see, such as one running as root,
  still lights the bar, as `?`.
- **Nothing polled.** camwatch waits on the kernel and PipeWire and uses no
  CPU between events.
- **Scriptable**: `camwatch list --json`.

## Installing

Prebuilt static binaries for x86_64 and ARM64 are attached to each
[GitHub release](https://github.com/JoeyLipton/camwatch/releases), with
SHA-256 checksums. They run on any Linux, whatever its libc:

```sh
version=v0.1.0
arch=x86_64   # or aarch64
name="camwatch-${version}-${arch}-linux"
curl -LO "https://github.com/JoeyLipton/camwatch/releases/download/${version}/${name}.tar.gz"
curl -LO "https://github.com/JoeyLipton/camwatch/releases/download/${version}/${name}.tar.gz.sha256"
sha256sum --check "${name}.tar.gz.sha256"
tar -xzf "${name}.tar.gz"
install -Dm755 "${name}/camwatch" ~/.local/bin/camwatch
install -Dm644 "${name}/camwatch.1" ~/.local/share/man/man1/camwatch.1
```

From 0.2.0 on, each archive and the binary in it carry a signed build
provenance attestation, which proves they were built by this repository's
release workflow from the tagged source:

```sh
gh attestation verify "${name}.tar.gz" -R JoeyLipton/camwatch
```

To build from source (Go 1.22 or newer):

```sh
git clone https://github.com/JoeyLipton/camwatch.git
cd camwatch
make install          # builds and installs camwatch and its man page to ~/.local
```

On Arch, `packaging/arch/PKGBUILD` builds a package from your checkout:
`cd packaging/arch && makepkg -si`.

## Getting started

Add a block to your i3blocks config, at the top so it appears at the left
edge of your status line, where it moves nothing else:

```ini
[camwatch]
command=~/.local/bin/camwatch watch
interval=persist
```

Then restart i3 (`$mod+Shift+r`). The block stays empty until something
uses the camera or microphone. Clicking it opens the menu. To open the menu
from the keyboard too:

```
bindsym $mod+Shift+v exec --no-startup-id ~/.local/bin/camwatch menu
```

The glyphs come from FontAwesome 4 (or a Nerd Font), and the colours need
pango markup (`markup=pango` in i3blocks). Without them, use
`camwatch watch --plain`, which prints `[CAM] zoom [MIC] firefox +1`.

**Other bars.** `camwatch watch --plain` prints a new line every time the
state changes, and an empty line when everything is idle. Any bar that
reads a command's output line by line can show it.

**Requirements.** Linux, read access to the devices (`/dev/video*`, usually
through the `video` group or your login seat, and `/dev/snd/*`), and
optionally PipeWire, `notify-send` and `rofi`.

## Usage

```
camwatch [-v] [command] [options]
```

| Command | What it does |
| --- | --- |
| `list [--json]` | List the processes using the camera or microphone (the default command). Prints nothing when idle. |
| `status [--plain]` | Print the status line once. |
| `watch [--plain] [--no-notify]` | Print the status line on every change and send notifications. For a status bar. |
| `menu` | Show who is using what in rofi; terminate a process after a confirmation. |
| `version`, `help` | |

`-v` logs every device open and close, and PipeWire's comings and goings,
to stderr. `man camwatch` has the details.

```console
$ camwatch list
KIND    PID    NAME      VIA
camera  4121   zoom      /dev/video0
mic     5493   firefox   pipewire (Digital Microphone)

$ camwatch list --json | jq -r '.[] | "\(.kind) \(.name)"'
camera zoom
mic firefox
```

Exit status: `0` success, `1` error, `2` bad usage.

## How it works

Nothing is polled.

1. **Devices.** inotify reports every open and close of the camera and
   microphone device nodes (`/dev/video*` and `/dev/snd/pcm*c`), and of
   devices being plugged in. Each event triggers a walk of `/proc/*/fd`.
   Open files are matched by device number rather than by path, so a device
   passed into a container under another name still counts.
2. **PipeWire.** PipeWire opens the hardware on behalf of applications, so
   `/proc` only shows `pipewire`. camwatch speaks PipeWire's native protocol
   itself (no libpipewire, no `pw-dump`) and follows its graph. A recording
   stream counts when it's running and fed by a camera or a microphone.
3. **Hidden holders.** Opens and closes are also counted. If a device is
   open but no process camwatch can see holds it (one running as root, or
   as another user), the bar shows `?` and a critical notification is sent.
   The count can only undercount, so it never invents a holder.

## What the names mean

camwatch believes the kernel over what a program says about itself:

- **Programs using a device directly** are named from `/proc/<pid>/exe`,
  which a process can't rewrite. Its argv[0] is used instead only when it
  leads to the same file (`arecord` is a link to `aplay`), so a program
  can't call itself "zoom" by setting argv[0].
- **PipeWire clients** are named from the process id PipeWire read from the
  socket, which comes from the kernel.
- **PulseAudio clients**, through pipewire-pulse, only have the process id
  and name the program reports. camwatch checks that claim against `/proc`
  and marks it *self-reported* when it doesn't hold up. The menu never
  offers to terminate a self-reported process id: a program could name
  any process it likes.
- **PipeWire's own daemons** are recognised by a root-owned executable, not
  by name, so a process called `pipewire` can't hide among them.
- **Terminate** checks that the process id still belongs to the same
  process, and signals it through a pidfd, so a recycled id is never hit.
- **Process names are cleaned** before they reach the bar, the menu or a
  notification: control characters, bidi overrides and markup can't
  inject lines or styling.

## Limitations

- A device opened and closed within about 20 ms (between two scans) isn't
  reported. Real capture takes longer, but a single-frame grab might not.
  Seeing who opened a device in the past needs fanotify, which needs root.
- If a visible process already holds a device, a hidden one holding it
  too isn't flagged. Neither is a hidden one that opened it before
  camwatch started.
- Every `/dev/video*` node counts as a camera, including nodes that don't
  capture, such as v4l2loopback devices.

## Troubleshooting

- **The block never appears.** Run `camwatch -v watch` in a terminal and
  use the camera or microphone: it logs what it sees. If that works, check
  the block's `command=` path; i3 doesn't always have `~/.local/bin` on its
  `PATH`.
- **Squares or `<span` in the bar.** Install FontAwesome and set
  `markup=pango`, or use `--plain`.
- **It shows `pipewire`.** camwatch couldn't reach the PipeWire socket, so
  it can't tell which program is behind the daemon. `camwatch -v list`
  says why.
- **It shows `?`.** A process camwatch isn't allowed to inspect (root, or
  another user) has the device open. `sudo fuser -v /dev/video0` names it.
- **No notifications.** camwatch uses `notify-send`; a notification daemon
  such as dunst must be running.

## Development

```sh
make test               # race detector; PipeWire is played by a scripted fake server
make live               # also talk to the running PipeWire daemon
make lint               # gofmt, vet, staticcheck when installed
scripts/screenshots.sh  # re-record docs/ in a throwaway X session (uses the real camera)
```

[CONTRIBUTING.md](CONTRIBUTING.md) covers pull requests and releases;
[SECURITY.md](SECURITY.md) covers reporting security issues privately.

## License

MIT
