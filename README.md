# camwatch

[![CI](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JoeyLipton/camwatch?sort=semver)](https://github.com/JoeyLipton/camwatch/releases/latest)
[![License: MIT](https://img.shields.io/github/license/JoeyLipton/camwatch)](LICENSE)

Know when your camera, microphone or screen is being used, and by which
program.

Phones and macOS put a dot on the screen while the camera or microphone is
live. Linux window managers show nothing. camwatch puts that light in your
status bar, names the process behind it, tells you the moment anything
starts or stops, and can alert you when it's a program you didn't expect.

It's a single static binary with no dependencies, and needs no particular
init system or desktop. It was built for i3 with i3blocks, speaks polybar's
and waybar's formats too, and never opens the camera or microphone itself.

![A browser joins a call: a red camera and an orange microphone light up in i3bar with the process name, and two notifications say so. When the call ends, both go away.](docs/demo.gif)

<sub>A browser joins a call: the camera and microphone light up in i3bar,
named, and dunst says so. When the call ends, both go away. Real
recordings, made by <code>scripts/screenshots.sh</code>.</sub>

<p>
  <img src="docs/menu.png" alt="camwatch menu: who is using the camera and the microphone" width="49%">
  <img src="docs/menu-details.png" alt="One user's details, with the option to terminate it" width="49%">
</p>

## Features

- **A light in your bar.** Invisible while nothing is live; a red camera,
  an orange microphone or a blue screen, each with the process name, the
  moment that changes. For i3blocks, polybar and waybar.
- **Notifications** when a program starts or stops using the camera,
  microphone or screen.
- **Alerts for the unexpected.** List the programs you expect (your browser,
  your video calls); anything else gets an urgent notification that stays
  until you dismiss it.
- **An access log** of every start and stop, so you can see what used your
  microphone while you were away.
- **Screen sharing** through PipeWire, as on Wayland, shows up too.
- **A menu** (rofi) showing who is using what, the executable and command
  line, and a terminate option behind a confirmation.
- **Sees through PipeWire.** Programs that reach the camera or microphone
  through PipeWire show up under their own name, not as "pipewire".
  Recording what your speakers play doesn't count as using the microphone.
- **Names you can trust.** Names come from the kernel, not from what a
  program says about itself. A program that claims to be another one is
  caught and marked. A process camwatch can't see, such as one running as
  root, still lights the bar, as `?`.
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

## Setting up your bar

### i3blocks

Add a block to your i3blocks config, at the top so it appears at the left
edge of your status line, where it moves nothing else:

```ini
[camwatch]
command=~/.local/bin/camwatch watch
interval=persist
```

Then restart i3 (`$mod+Shift+r`). The block stays empty until something
uses the camera, microphone or screen. Clicking it opens the menu. To open
the menu from the keyboard too:

```
bindsym $mod+Shift+v exec --no-startup-id ~/.local/bin/camwatch menu
```

The glyphs come from FontAwesome 4 (or a Nerd Font), and the colours need
pango markup (`markup=pango` in i3blocks). Without them, use
`camwatch watch --plain`, which prints `[CAM] zoom [MIC] firefox +1`.

### polybar

```ini
[module/camwatch]
type = custom/script
exec = ~/.local/bin/camwatch watch --format polybar
tail = true
click-left = ~/.local/bin/camwatch menu &
```

One of the bar's fonts needs the FontAwesome glyphs, for example
`font-1 = "FontAwesome:size=10"`.

### waybar

```json
"custom/camwatch": {
    "exec": "~/.local/bin/camwatch watch --format waybar",
    "return-type": "json",
    "on-click": "~/.local/bin/camwatch menu"
}
```

The module is hidden while nothing is live. It gets the classes `camera`,
`mic` and `screen` for what is in use, and `unexpected` or `hidden` when
something should catch your eye:

```css
#custom-camwatch.unexpected { background: #e53935; color: #ffffff; }
```

The menu needs a rofi that runs on Wayland (rofi 2.0 or rofi-wayland).

### Anything else

`camwatch watch --plain` prints a new line every time the state changes,
and an empty line when everything is idle. Any bar that reads a command's
output line by line can show it.

**Requirements.** Linux, read access to the devices (`/dev/video*`, usually
through the `video` group or your login seat, and `/dev/snd/*`), and
optionally PipeWire, `notify-send` and `rofi`.

## Rules and alerts

Tell camwatch which programs you expect in `~/.config/camwatch/config`, and
anything else stands out:

```ini
# Programs you expect to use the camera, microphone or screen.
expect = firefox chromium
expect mic = discord
expect camera = "/home/me/Apps/Zoom Workplace.AppImage"

# Which notifications to send: all (the default), unexpected or none.
notify = all
```

camwatch reads the file when it starts, so restart your bar after editing
it. Expected programs get quiet notifications. Anything else gets a critical
one, "Unexpected microphone use", which dunst and most notification daemons
keep on screen until you dismiss it; with `notify = unexpected` those are
the only ones you get.

Rules are only as good as the names they match, so they only match names
the kernel vouches for:

- A **bare name** such as `firefox` matches only a program installed
  system-wide (a root-owned executable). A program in your home directory
  can't pass itself off as one by being called `firefox`.
- A **full path** matches exactly that executable, wherever it is: use it
  for AppImages and things you built yourself.
- A program whose identity can't be checked is never expected.

## The access log

`camwatch watch` writes a line for every start and stop to
`~/.local/state/camwatch/access.log` (`$XDG_STATE_HOME`), readable only by
you. `camwatch log` prints it:

```console
$ camwatch log
2026-11-28T16:46:58-05:00 on  mic parec pid=379830 exe=/usr/bin/pacat via=pipewire source="Digital Microphone" trust=kernel expected=yes
2026-11-28T16:46:59-05:00 on  mic pw-record pid=379954 exe=/usr/bin/pw-cat via=pipewire source="Digital Microphone" trust=kernel expected=no
2026-11-28T16:47:01-05:00 off mic pw-record pid=379954 exe=/usr/bin/pw-cat via=pipewire source="Digital Microphone" trust=kernel expected=no
```

It rotates to `access.log.1` at 1 MiB. With two bars running camwatch, only
one writes. `log = off` turns it off, and `log = /some/path` moves it.

## Usage

```
camwatch [-v] [command] [options]
```

| Command | What it does |
| --- | --- |
| `list [--json]` | List the processes using the camera, microphone or screen (the default command). Prints nothing when idle. |
| `status [--format F]` | Print the status line once. |
| `watch [--format F] [--no-notify]` | Print the status line on every change, notify, and log. For a status bar. |
| `menu` | Show who is using what in rofi; terminate a process after a confirmation. |
| `log` | Print the access log. |
| `version`, `help` | |

`--format` is `i3blocks` (pango markup, the default), `plain`, `polybar` or
`waybar`; `--plain` is short for `--format plain`.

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

Nothing is polled, and nothing depends on an init system.

1. **Devices.** inotify reports every open and close of the camera and
   microphone device nodes (`/dev/video*` and `/dev/snd/pcm*c`), and of
   devices being plugged in. Each event triggers a walk of `/proc/*/fd`.
   Open files are matched by device number rather than by path, so a device
   passed into a container under another name still counts.
2. **PipeWire.** PipeWire opens the hardware on behalf of applications, so
   `/proc` only shows `pipewire`. camwatch speaks PipeWire's native protocol
   itself (no libpipewire, no `pw-dump`) and follows its graph. A recording
   stream counts when it's running and fed by a camera, a microphone or a
   screencast; recording what your speakers play doesn't count.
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
- **PulseAudio clients**, through pipewire-pulse, only tell PipeWire the
  process id and name they claim, and anything can claim to be Firefox.
  camwatch asks the kernel which processes are connected to the PulseAudio
  socket (`sock_diag`, no privileges needed). A claim holds only if the
  named process is connected, runs the named program, and no more clients
  make the claim than it has connections; a sandboxed (Flatpak) app's pid
  is mapped back through its pid namespace. Anything else is marked
  *self-reported*, and the menu never offers to terminate it.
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
- Screen sharing is seen when it goes through PipeWire, as it does on
  Wayland. On X11 any program can read the screen without asking anyone,
  and nothing can see that.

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
- **A program you listed is still "not expected".** `camwatch list --json`
  shows its `exe` and `trust`. A bare name only matches a root-owned
  executable, so for anything in your home directory give the full path. A
  `self-reported` program can't be matched at all.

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
