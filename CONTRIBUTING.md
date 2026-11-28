# Contributing to camwatch

Thanks for helping. Bug reports, ideas and pull requests are all welcome.

## Setting up

You need Go (the version in `go.mod` or newer). No camera, microphone or
PipeWire is needed for the tests.

```sh
make test   # go test -race ./...
make lint   # gofmt, go vet, staticcheck (if installed)
make build  # ./camwatch
make live   # optional: also talk to your running PipeWire daemon
```

The tests play PipeWire with a scripted fake server that speaks the real
wire protocol (`internal/pw/fake_test.go`), watch temporary files instead
of devices, and stub out `notify-send` and `rofi`, so they never touch your
camera, microphone or desktop.

## Pull requests

- Keep a change focused on one thing, and explain what it fixes or adds.
- Add a test. PipeWire behaviour can almost always be reproduced against
  the fake server. Extend it if it lacks something.
- Prefer what the kernel says over what a program says about itself, and
  never offer to signal a process whose id a program reported itself.
- Anything that reaches the bar, rofi or a notification goes through
  `watch.Clean` and, for markup, `watch.Escape`.
- Note user-visible changes in `CHANGELOG.md`, under the next version's
  heading, marked `(unreleased)`.

If you change what the bar, notifications or menu look like,
`scripts/screenshots.sh` re-records the images in `docs/`.

## Releasing

1. Replace `(unreleased)` in `CHANGELOG.md` with the date and update the
   version in `doc/camwatch.1`.
2. Merge that to `main`, then tag it: `git tag -a vX.Y.Z -m "camwatch X.Y.Z"`
   and `git push origin vX.Y.Z`.
3. The release workflow tests and builds both architectures on native
   runners, attests their provenance, and publishes the GitHub release with
   the changelog section as its notes.
