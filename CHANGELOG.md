# Changelog

## 0.2.0 (unreleased)

- **Security:** a PulseAudio program could pass itself off as another one.
  0.1.0 believed a claimed pid and program name whenever that pid ran that
  program, so anything recording the microphone could claim to be your
  running Firefox and be shown, verified, as "firefox". Claims are now
  checked against the kernel's list of connections to the PulseAudio
  socket: the named process must hold one, and no more clients may make the
  claim than it holds. Impostors are marked "self-reported", and the menu
  shows no details of the process they named.
- PulseAudio programs in a Flatpak sandbox are now recognised, by mapping
  their pid back through their pid namespace.
- Expect rules in `~/.config/camwatch/config`: list the programs you expect
  to use the camera, microphone or screen, and anything else gets an urgent
  notification ("Unexpected microphone use") that stays until dismissed. A
  bare name only matches a program installed system-wide; a full path
  matches that executable. `notify = unexpected` keeps only those alerts.
- An access log, `~/.local/state/camwatch/access.log`, records every start
  and stop; `camwatch log` prints it.
- Screen sharing through PipeWire, as on Wayland, shows in blue. A screencast
  used to be counted as the camera.
- `--format polybar` and `--format waybar` (JSON, with CSS classes). `--plain`
  is now short for `--format plain`.
- With a broken config file, `watch` says so in the bar instead of exiting
  silently.
- The menu is as tall as its rows, instead of the rofi theme's default
  height, and a process's details only list its user when it isn't you.
- With `-v`, `list`, `status` and `menu` say why PipeWire couldn't be
  reached, when it can't.
- A man page, `camwatch(1)`. It's in the release archives, and
  `make install` installs it.
- `packaging/arch/PKGBUILD` builds an Arch package from a checkout.
- Release archives, and the binaries in them, come with a signed build
  provenance attestation: `gh attestation verify <file> -R JoeyLipton/camwatch`.
- The README has a demo and screenshots, recorded from a real run by
  `scripts/screenshots.sh`.

## 0.1.0 (2026-11-28)

The first release.

- `camwatch watch` is a status-bar light for i3blocks (`interval=persist`).
  It is hidden while the camera and microphone are idle and shows the
  process using them the moment that changes, with a desktop notification.
  Clicking it opens the menu.
- `camwatch menu` shows in rofi who is using what, with details, and can
  terminate a process after a confirmation.
- `camwatch list [--json]` and `camwatch status [--plain]` for scripts and
  other bars.
- Direct V4L2 and ALSA users are found through inotify and `/proc`,
  PipeWire capture streams through a built-in client for PipeWire's native
  protocol, and device holders camwatch cannot see (root, other users) by
  counting opens and closes.
- Static binaries for x86_64 and ARM64 (aarch64) Linux are attached to the
  release.
