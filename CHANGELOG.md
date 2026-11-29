# Changelog

## 1.0.0 (2026-11-28)

The first stable release. From here on, the commands, the config file, the
log format and the JSON output won't change in ways that break your setup
during 1.x.

- The menu now works with fuzzel, wofi and dmenu, not just rofi. camwatch
  uses the first one it finds, or the one you pick with `menu = ...` in the
  config file.
- New `camwatch check` command. It shows your settings and which running
  programs each expect rule matches, so you can see why something counts
  as unexpected.
- The README, man page and help text are rewritten in plainer language.

## 0.2.0 (2026-11-28)

- **Security fix.** In 0.1.0, a program using the mic through PulseAudio
  could pretend to be another program, like your Firefox, and camwatch
  believed it. Now camwatch asks the kernel which programs are really
  connected to PulseAudio and checks the claim. A program that pretends is
  marked "self-reported", and the menu won't show the other program's
  details or offer to stop it.
- Apps in a Flatpak sandbox are now recognised properly.
- You can list the programs you expect in `~/.config/camwatch/config`.
  Anything else gets an urgent notification that stays up until you close
  it. With `notify = unexpected` you only get those.
- A log of every start and stop, in `~/.local/state/camwatch/access.log`.
  `camwatch log` shows it.
- Screen sharing through PipeWire, like on Wayland, now shows up in blue.
  Before, it was counted as the camera.
- New formats for polybar and waybar: `--format polybar` and
  `--format waybar`.
- If the config file has a mistake, the bar says so instead of going blank.
- The menu is only as tall as it needs to be, and it no longer shows your
  own username.
- `-v` now explains why camwatch couldn't reach PipeWire.
- A man page, so `man camwatch` works.
- A PKGBUILD for building an Arch package.
- Release downloads are signed by GitHub, so you can check them with
  `gh attestation verify`.
- Screenshots and a demo in the README.

## 0.1.0 (2026-11-28)

The first release.

- `camwatch watch` puts a light in your i3blocks bar. It's hidden when
  nothing is in use and shows the program's name when the camera or mic is
  on. It also sends a notification, and clicking it opens a menu.
- `camwatch menu` shows what's using what in rofi, and can stop a program
  after asking first.
- `camwatch list` and `camwatch status` for scripts and other bars.
- It finds programs that use the camera or mic directly, and apps that go
  through PipeWire.
- Downloads for x86_64 and ARM64 Linux.
