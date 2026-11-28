# Security

camwatch tells you who is using your camera, microphone and screen. So if
you find a way to use them without camwatch noticing, or a way to make it
show the wrong program, that's a security problem. The same goes for
anything that tricks the menu into stopping the wrong program. I'd really
like to hear about it.

## Reporting a problem

Please report it privately through
[GitHub's private vulnerability reporting](https://github.com/JoeyLipton/camwatch/security/advisories/new)
instead of opening a public issue. It helps to include:

- the output of `camwatch --version`
- your distribution and PipeWire version (`pipewire --version`)
- how to make it happen

The README lists the known limits under "Limits". If you find an easier
way around one of them than the README suggests, that's worth reporting
too.

I'll reply within a week. Fixes go out in a new release and are listed in
[CHANGELOG.md](CHANGELOG.md).

## Supported versions

Only the latest release gets security fixes.
