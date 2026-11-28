# camwatch

[![CI](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JoeyLipton/camwatch?sort=semver)](https://github.com/JoeyLipton/camwatch/releases/latest)
[![License: MIT](https://img.shields.io/github/license/JoeyLipton/camwatch)](LICENSE)

Phones and macOS show a dot when the camera or microphone is on. i3 shows
nothing. camwatch is that dot for Linux window-manager setups, and it also
tells you **which process** is using the device.

- **a status-bar light** (`camwatch watch`): the block shows only while
  something is live, and updates the moment that changes;
- **a notification** when a process starts or stops using the camera or mic;
- **a rofi menu** (`camwatch menu`) to see who is using what, and terminate
  it;
- **a scriptable CLI** (`camwatch list [--json]`).

It is one static binary with no dependencies, and it never opens the
camera or microphone itself.

In the bar it is a red camera glyph and an orange microphone glyph
(FontAwesome), each followed by the process name: `[cam] zoom  [mic] firefox`.
It shows nothing at all while both are idle.

## Install

### Prebuilt binaries

Every [release](https://github.com/JoeyLipton/camwatch/releases) has static
binaries for x86_64 and ARM64 (aarch64), built and tested on each
architecture, each with a `.sha256` file. They run on any Linux, whatever
its libc.

```sh
version=v0.1.0
arch=x86_64   # or aarch64
name="camwatch-${version}-${arch}-linux"
curl -LO "https://github.com/JoeyLipton/camwatch/releases/download/${version}/${name}.tar.gz"
curl -LO "https://github.com/JoeyLipton/camwatch/releases/download/${version}/${name}.tar.gz.sha256"
sha256sum --check "${name}.tar.gz.sha256"
tar -xzf "${name}.tar.gz"
install -Dm755 "${name}/camwatch" ~/.local/bin/camwatch
```

### From source

```sh
git clone https://github.com/JoeyLipton/camwatch.git
cd camwatch
make                  # gofmt + vet + tests + build
make install          # installs to ~/.local/bin (PREFIX and DESTDIR are honoured)
```

### With Go

```sh
go install github.com/joeylipton/camwatch@latest
```

## Requirements

- Linux with procfs and inotify.
- Read access to the device nodes: `/dev/video*` (usually the `video`
  group, or the seat ACL logind grants) and `/dev/snd/pcm*`.
- Optional:
  - PipeWire, to see which application a PipeWire stream belongs to;
  - FontAwesome 4 (or a Nerd Font) for the bar glyphs; `--plain` needs no
    icon font;
  - `notify-send` for notifications, `rofi` for `menu`.

## i3blocks

```ini
[camwatch]
command=~/.local/bin/camwatch watch
interval=persist
```

i3blocks must use pango markup (`markup=pango`, globally or in the block),
or use `camwatch watch --plain`. When nothing is live the line is empty,
so i3blocks hides the block. Clicking the block opens `camwatch menu`.

For polybar, waybar or a script, `camwatch watch --plain` prints a line such
as `[CAM] zoom [MIC] firefox +1` every time the state changes.

## Usage

```
camwatch [-v] [command] [options]
```

| Command | What it does |
| --- | --- |
| `list [--json]` | List the processes using the camera or microphone (the default). Prints nothing when idle. |
| `status [--plain]` | Print the status line once. |
| `watch [--plain] [--no-notify]` | Print the status line on every change and notify. |
| `menu` | rofi menu: details for each user; terminate one, after a confirmation. |
| `version`, `help` | |

`-v` logs every device open and close and every PipeWire reconnect to
stderr.

```console
$ camwatch list
KIND    PID    NAME     VIA
camera  4121   zoom     /dev/video0
mic     5493   firefox  pipewire (Digital Microphone)
```

Exit codes: `0` success, `1` runtime error, `2` usage error.

## How it works

Nothing is polled.

1. **Devices.** inotify watches every `/dev/video*` and `/dev/snd/pcm*c`
   node for opens and closes, and `/dev` for hotplug. Each event triggers a
   walk of `/proc/*/fd`. Fds are matched on the device number, not the
   path, so a device bind-mounted under another name in a container still
   matches.
2. **PipeWire.** The PipeWire daemons open the hardware on behalf of
   applications, so `/proc` only shows `pipewire`. camwatch speaks
   PipeWire's native protocol directly (no libpipewire, no `pw-dump`). It
   subscribes to the registry, and it counts a capture stream when the
   stream is *running* and linked from a camera or microphone source.
   Recording a sink monitor or another app's output does not count.
3. **Hidden holders.** The open and close events are also counted. If a
   device is open but no process camwatch can see holds it (a root process,
   another user), the block shows `?` and a critical notification is sent.
   The count starts at zero and never goes negative. It can only undercount
   the open files of a device, so it never invents a holder.

## What the names mean

camwatch prefers what the kernel says over what an application says about
itself:

- **Direct users** are named from `/proc/<pid>/exe`, which a process cannot
  rewrite. The argv[0] name is used instead only when it resolves to the
  same file (`arecord` is a link to `aplay`). So a binary cannot borrow the
  name "zoom" by setting argv[0].
- **Native PipeWire clients** are named from `pipewire.sec.pid`, the peer
  pid PipeWire read from the socket (`SO_PEERCRED`).
- **PulseAudio clients** (through pipewire-pulse) only have the pid and
  binary name the application reports. camwatch checks the claim against
  `/proc` and marks it *self-reported* when it does not hold up. `menu`
  never offers to terminate a self-reported pid: an application could name
  your editor's pid.
- The PipeWire daemons are recognised by a root-owned executable, not by
  name, so a process called `pipewire` cannot hide in their place.
- `menu` signals through a pidfd after re-checking the process start time,
  so a recycled pid is never signalled.
- Process names are cleaned before they reach the bar, rofi or a
  notification: control characters, bidi overrides and markup cannot
  inject lines or styling.

## Limitations

- A device opened and closed within ~20 ms (between two scans) is not
  reported. Real capture takes longer, but a single-frame grab might not.
  Seeing *who* opened a device in the past needs fanotify, which needs root.
- If a visible process already holds a device, a hidden one holding it too
  is not flagged.
- A process that already held a device open before camwatch started, and
  is invisible to it, is not detected.
- Every `/dev/video*` node counts as a camera, including capture-less nodes
  such as UVC metadata or v4l2loopback devices.

## Development

```sh
make test     # race detector; PipeWire is played by a scripted fake server
make live     # also query the running PipeWire daemon
make lint     # gofmt, vet, staticcheck when installed
```

Releases are cut by pushing an annotated tag (`git tag -a v0.2.0 -m
"camwatch 0.2.0"`) on a commit whose CHANGELOG.md has a `## 0.2.0` section.
The release workflow tests and builds both architectures on native
runners, attaches the archives to a draft release with that section as its
notes, and publishes it once everything is attached.

## License

MIT
