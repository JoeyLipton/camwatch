# camwatch

[![CI](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/JoeyLipton/camwatch/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JoeyLipton/camwatch?sort=semver)](https://github.com/JoeyLipton/camwatch/releases/latest)
[![License: MIT](https://img.shields.io/github/license/JoeyLipton/camwatch)](LICENSE)

See when your camera, microphone or screen is being used, and by which
program.

Phones and Macs show a little dot when the camera or mic is on. Linux
window managers like i3 show nothing, so I made camwatch. It puts a light
in your status bar with the name of the program, sends a notification when
something starts or stops, and can warn you when it's a program you didn't
expect.

It's one small program with nothing else to install. I built it for i3 and
i3blocks, but it works with polybar, waybar and most other bars too. It
never opens your camera or mic itself.

![A browser joins a call: a red camera and an orange microphone light up in the bar with the program's name, and two notifications pop up. When the call ends, both go away.](docs/demo.gif)

<sub>A browser joins a call, and the camera and mic light up in the bar.
These are real recordings, made with <code>scripts/screenshots.sh</code>.</sub>

<p>
  <img src="docs/menu.png" alt="The menu, listing what is using the camera and the mic" width="49%">
  <img src="docs/menu-details.png" alt="The details of one program, with an option to stop it" width="49%">
</p>

## What it does

- **A light in your bar.** It's hidden when nothing is in use. When
  something is, you see a red camera, an orange mic or a blue screen, with
  the program's name next to it.
- **Notifications** when a program starts or stops using the camera, mic
  or screen.
- **Warnings for programs you didn't expect.** Tell camwatch which programs
  you're fine with, like your browser. Anything else gets an urgent
  notification that stays up until you close it.
- **A log** of everything that used your camera, mic or screen, and when.
- **A menu** with the details of each program and a button to stop it.
  It uses rofi, fuzzel, wofi or dmenu, whichever you have.
- **Names you can trust.** camwatch asks the kernel who is really using a
  device instead of believing what programs say about themselves. A
  program pretending to be another one gets caught.

## Installing

Download the file for your computer from the
[latest release](https://github.com/JoeyLipton/camwatch/releases/latest)
(`x86_64` for most PCs, `aarch64` for ARM machines like a Raspberry Pi):

```sh
version=v1.0.0
arch=x86_64
name="camwatch-${version}-${arch}-linux"
curl -LO "https://github.com/JoeyLipton/camwatch/releases/download/${version}/${name}.tar.gz"
tar -xzf "${name}.tar.gz"
install -Dm755 "${name}/camwatch" ~/.local/bin/camwatch
install -Dm644 "${name}/camwatch.1" ~/.local/share/man/man1/camwatch.1
```

Each download comes with a checksum file, and is signed by GitHub, so you
can check it's the real thing with
`gh attestation verify "${name}.tar.gz" -R JoeyLipton/camwatch`.

To build it yourself, you need Go 1.22 or newer:

```sh
git clone https://github.com/JoeyLipton/camwatch.git
cd camwatch
make install   # installs to ~/.local
```

On Arch, you can also build a package with
`cd packaging/arch && makepkg -si`.

## Adding it to your bar

### i3blocks

Put this at the top of your i3blocks config, so the light shows up at the
left edge of your bar without pushing anything around:

```ini
[camwatch]
command=~/.local/bin/camwatch watch
interval=persist
```

Restart i3 with `$mod+Shift+r`. Click the light to open the menu. If you
also want a key for the menu, add this to your i3 config:

```
bindsym $mod+Shift+v exec --no-startup-id ~/.local/bin/camwatch menu
```

The icons need the FontAwesome font, and the colours need `markup=pango`
in your i3blocks config. If you'd rather not, use `camwatch watch --plain`,
which shows plain text like `[CAM] zoom [MIC] firefox`.

### polybar

```ini
[module/camwatch]
type = custom/script
exec = ~/.local/bin/camwatch watch --format polybar
tail = true
click-left = ~/.local/bin/camwatch menu &
```

One of your bar's fonts needs the FontAwesome icons, for example
`font-1 = "FontAwesome:size=10"`.

### waybar

```json
"custom/camwatch": {
    "exec": "~/.local/bin/camwatch watch --format waybar",
    "return-type": "json",
    "on-click": "~/.local/bin/camwatch menu"
}
```

You can style it with the classes `camera`, `mic`, `screen`, `unexpected`
and `hidden`, for example:

```css
#custom-camwatch.unexpected { background: #e53935; color: #ffffff; }
```

### Other bars

`camwatch watch --plain` prints a new line every time something changes,
and an empty line when nothing is in use. Any bar that can show the output
of a command should work.

## Settings

Settings go in `~/.config/camwatch/config`. You don't need the file at all,
but this is what it can hold:

```ini
# Programs you're fine with. Anything else gets an urgent notification.
expect = firefox chromium

# You can also expect a program for just the camera, mic or screen.
expect mic = discord

# For programs in your home folder, like an AppImage, give the full path.
expect camera = "/home/me/Apps/Zoom Workplace.AppImage"

# Which notifications to send: all (the default), unexpected or none.
notify = all

# Where the log goes, or "off".
log = ~/.local/state/camwatch/access.log

# Which menu to use. By default camwatch uses the first one it finds of
# rofi, fuzzel, wofi and dmenu.
menu = fuzzel
```

camwatch reads this when it starts, so restart your bar after you change it.

A plain name like `firefox` only counts for programs installed on the
system, not ones in your home folder. That way a random program can't get
a pass just by calling itself `firefox`. If a program you expect still
shows up as unexpected, run `camwatch check`. It lists each rule and the
running programs it matches:

```console
$ camwatch check
Config file: /home/me/.config/camwatch/config

Notifications: all
Access log:    /home/me/.local/state/camwatch/access.log
Menu:          rofi (/usr/bin/rofi)

expect firefox (camera, mic and screen)
  matches /usr/lib/firefox/firefox (20 processes)

expect discord (mic)
  nothing running matches it right now
```

## The log

While it runs, camwatch writes a line to
`~/.local/state/camwatch/access.log` every time something starts or stops.
Only you can read it. `camwatch log` shows it:

```console
$ camwatch log
2026-11-28T16:46:58-05:00 on  mic parec pid=379830 exe=/usr/bin/pacat via=pipewire source="Digital Microphone" trust=kernel expected=yes
2026-11-28T16:46:59-05:00 on  mic pw-record pid=379954 exe=/usr/bin/pw-cat via=pipewire source="Digital Microphone" trust=kernel expected=no
2026-11-28T16:47:01-05:00 off mic pw-record pid=379954 exe=/usr/bin/pw-cat via=pipewire source="Digital Microphone" trust=kernel expected=no
```

When the log reaches 1 MB, it's moved to `access.log.1` and a new one
starts.

## Commands

| Command | What it does |
| --- | --- |
| `camwatch` or `camwatch list` | Show what's using the camera, mic or screen right now. Add `--json` for JSON. |
| `camwatch watch` | Keep running for your bar. Add `--format` for polybar or waybar, or `--no-notify` to turn off notifications. |
| `camwatch status` | Print the bar line once. |
| `camwatch menu` | Open the menu. |
| `camwatch check` | Show your settings and what each rule matches. |
| `camwatch log` | Show the log. |

Add `-v` to any of them to see what camwatch is doing. `man camwatch` has
all the details.

## How it works

camwatch doesn't check things on a timer. It waits for the kernel to say a
device was opened or closed, and for PipeWire to say something changed.
Then it looks at which programs have the device open.

Most apps don't open the camera or mic themselves. They go through
PipeWire, the program that handles sound and video on most Linux desktops,
so at first it looks like PipeWire is the one using everything. camwatch
talks to PipeWire directly to find out which app is really behind it.

## How it knows who's who

Programs can lie about their name. camwatch tries hard not to believe them:

- It names programs after the file they were started from, which a program
  can't change.
- For apps that use the mic through PulseAudio, the app tells PipeWire its
  own name and process ID, and anything could claim to be Firefox. So
  camwatch asks the kernel which programs are really connected, and checks
  the claim against that. If the claim doesn't hold up, it's marked
  "self-reported", and the menu won't offer to stop it.
- If something has your camera or mic open but camwatch isn't allowed to
  see what it is (because it runs as root or another user), the bar shows
  a `?` and you get an urgent notification.
- Program names are cleaned up before they're shown, so a program with a
  strange name can't mess up your bar or the menu.

## Limits

- If a program opens and closes the camera or mic within a split second,
  camwatch may miss it.
- If a program camwatch can see already has a device open, a hidden one
  using it at the same time won't be flagged.
- Every `/dev/video` device counts as a camera, even virtual ones.
- Screen sharing only shows up when it goes through PipeWire, which is how
  it works on Wayland. On X11, any program can read your screen without
  asking, and nothing can detect that.

## If something's wrong

- **Nothing shows up in the bar.** Run `camwatch -v watch` in a terminal and
  use your camera or mic. It prints what it sees. If that works, check the
  path to camwatch in your bar's config.
- **Squares or `<span` show up in the bar.** Install FontAwesome and turn on
  `markup=pango`, or use `--plain`.
- **It says `pipewire` instead of an app's name.** camwatch couldn't reach
  PipeWire. `camwatch -v list` says why.
- **It shows a `?`.** Something camwatch can't look at, like a program
  running as root, has the device open. `sudo fuser -v /dev/video0` shows
  what it is.
- **No notifications.** camwatch needs `notify-send` and a notification
  daemon like dunst.
- **A program you expect still counts as unexpected.** Run `camwatch check`.

## Working on camwatch

```sh
make test               # run the tests (no camera or mic needed)
make live               # also talk to your real PipeWire
make lint               # check formatting and common mistakes
scripts/screenshots.sh  # redo the images in docs/ (uses your real camera)
```

See [CONTRIBUTING.md](CONTRIBUTING.md) to help out, and
[SECURITY.md](SECURITY.md) to report a security problem privately.

## License

MIT
