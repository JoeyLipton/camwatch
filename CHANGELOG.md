# Changelog

## 0.2.0 (unreleased)

- The menu is as tall as its rows, instead of the rofi theme's default
  height.
- A process's details only list its user when it isn't you.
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
