# pupitre

A control desk ("pupitre") for a Proxmox host on an Elgato Stream Deck, and the
pure-Go Stream Deck library it is built on: no cgo and no hidapi, so it
builds as one static binary.

| Package | What it does |
|---|---|
| `streamdeck` | Device access over Linux hidraw: enumerate, open, key images, brightness, reset, serial and firmware, key events |
| `tile` | Drawing key faces: text that shrinks and wraps to fit, vector icons (built-in set plus any SVG path), sparklines, bar charts, bars, gauges, images |
| `panel` | Live panels: keys that redraw themselves, only changed keys sent, press vs hold with a progress bar, idle dimming, exit screen |
| `cmd/sdtool` | CLI: `list`, `brightness`, `reset`, `image`, `text`, `icons`, `demo` |

## Supported decks

Original V2, MK.2 and its variants (15 keys); XL and XL V2 (32); Mini and Mini
MK.2 (6, BMP); Neo (8 keys only). Not supported: Plus (dials and touch
strip), Pedal, Studio, and the first Original (`0x0060`). Only the MK.2 has
been tested on hardware; the other models follow the protocol of
python-elgato-streamdeck.

## Example

```go
dev, err := streamdeck.OpenFirst()
if err != nil { log.Fatal(err) }
defer dev.Close()

cpu := tile.NewHistory(60)
p := panel.New(dev, panel.Options{DimAfter: 10 * time.Minute})
p.Set(0, panel.Graph(cpu, func(v float64, ok bool) string { return fmt.Sprintf("CPU %.0f%%", v) },
	tile.GraphStyle{Min: 0, Max: 100}))
p.Set(1, &panel.Key{
	Draw: func(c *tile.Canvas, s panel.State) {
		c.Fill(tile.Green)
		c.Icon(tile.Icons["power"], tile.Box(20, 8, 32, 32), tile.White)
		c.Text(tile.Box(2, 46, 68, 20), "Windows", tile.TextStyle{Size: 13, MinSize: 8})
	},
	OnHold: func() { go shutdown() }, // held 1.5 s; a bar fills while held
})
p.Run(ctx) // until ctx ends or the deck goes away
```

Icons from SVG sets work too:
`tile.SVGIcon("name", 24, "M12 2a10 10 0 1 0 0 20...")` or
`tile.SVGStrokeIcon(...)` for stroked sets such as Lucide.

## Presses

| Key fields | Behaviour |
|---|---|
| `OnPress` only | runs on release, whatever the length |
| `OnHold` or `Holds` | release before the first level = tap (`OnPress`); release later runs the deepest level reached; the last level runs as soon as it is reached |
| `OnDoubleTap` | two taps within 300 ms; a lone tap waits for that window, so only keys with `OnDoubleTap` pay the delay; a tap followed by a hold runs only the hold (the first tap is dropped) |
| `Repeat` | `OnPress` on key down, then every `Repeat` after `RepeatDelay` (400 ms) while held; no holds |
| `OnDown` | as the key goes down, before anything else; use it to note what the key showed, so the release acts on that |
| `OnRelease` | every finished press, with its duration, the hold level that ran (-1 for a tap) and the tap count |
| `CanHold` | turns the holds off for the moment; every press is then a tap |
| `HoldsFunc` | hold levels that depend on the moment; asked when the key goes down, once per tick while held, and at the release |

A press belongs to the key that was set when it went down: if `Set`
replaces the key meanwhile, the release, holds and repeats still go to the
old key, and a tap still waiting for a double tap is dropped. A press that
wakes a dimmed deck does nothing else (no `OnDown` either). A callback that
panics is logged through `Options.Logf` and the panel carries on.
`SetOptions` changes brightness, timings and the rest while the panel runs.

```go
p.Set(5, &panel.Key{
	Draw:    drawWindows,
	OnPress: showHint,
	Holds: []panel.Hold{
		{After: time.Second, Label: "shut down", Do: shutdown},
		{After: 4 * time.Second, Label: "force stop", Do: kill},
	},
})
```

While a key with holds is held, the panel draws a progress bar with a notch
per level, and the label of the level a release would run (grey until the
first level is reached); a level with `Danger: true` (hard to undo) fills
the bar in red. `Options.NoHoldBar` turns that off; `State` carries
`Holding`, `HoldProgress`, `HoldMarks`, `HoldLevel`, `HoldLabel`,
`HoldDanger` and `Taps` for keys that draw it themselves.

## Build and test

CI (`.github/workflows/ci.yml`) checks gofmt, runs `go vet` and
`go test -race` on every push and pull request, and builds Debian packages
for amd64, arm64 and armhf (downloadable from the run's artifacts). Pushing a
`v*` tag also publishes a GitHub release with the packages:

```sh
git tag v0.1.0 && git push origin v0.1.0
```

Build a package locally with `packaging/build-deb.sh [VERSION [ARCH]]`
(needs `dpkg-deb`; output in `dist/`). It installs `/usr/bin/pupitre`,
`/usr/bin/sdtool`, `pupitre.service` (enabled and started on first install),
a udev rule giving every Stream Deck a `/dev/streamdeck` link, and a default
`/etc/pupitre/config.json` (a conffile, kept on upgrade) that lists the
host's VMs automatically; a fuller example is in
`/usr/share/doc/pupitre/examples/`. Installing over a hand-made setup moves
an existing `/etc/pupitre.json` to `/etc/pupitre/conf.d/50-pupitre.json`.

```sh
apt install ./pupitre_0.1.0_amd64.deb
```

Run `go vet ./...` and `go test ./...` anywhere. Release binaries and race
tests (`go test -race ./...`, which needs cgo) are built on a build host:

```sh
rsync -a --delete --exclude '.git/' --exclude '/.crush/' ./ <build-host>:pupitre/
ssh <build-host> 'cd pupitre && go test -race ./... && CGO_ENABLED=0 go build -trimpath -o sdtool ./cmd/sdtool'
```

The deck is plugged into the Proxmox host (`/dev/streamdeck`). Stop
`pupitre` before driving it from another program, or both will draw on it.

Without a deck, `sdtool demo -preview out.png -model xl` renders the demo to
a PNG, and `TILE_GALLERY=/tmp/g.png go test ./tile -run Gallery` renders
every icon and widget.

## pupitre (pve2 front panel)

`cmd/pupitre` is the Proxmox panel running on pve2 as `pupitre.service`
(`/usr/local/bin/pupitre`; the unit and an example config are in
`deploy/`).

### Configuration

The service reads `/etc/pupitre/config.json`, then every
`/etc/pupitre/conf.d/*.json` in name order, each one overriding the
previous: objects merge key by key, lists and plain values are replaced, and
`null` removes a setting (back to its default). Keep `config.json` as
shipped and put your changes in drop-ins, for example:

```sh
# /etc/pupitre/conf.d/10-vms.json: my VMs first, with my labels and icons
{"vms": [{"vm": 101, "label": "Windows", "icon": "windows"}]}

# /etc/pupitre/conf.d/20-keys.json: network instead of temperature on key 14
{"keys": {"14": {"stat": "net"}}}
```

Files are re-read every 2 s, so adding, editing or removing one takes effect
at once (the log says which files were loaded). Before saving, check the
result and see what pupitre will use:

```sh
pupitre -check          # exit status 1 on any problem
pupitre -print-config   # the files read, then the merged config with defaults
```

Run by hand as a normal user (previews, the web simulator), pupitre reads
`~/.config/pupitre/config.json` instead when that file exists. `-config FILE`
reads only that file. A config at the old place, `/etc/pupitre.json`, is
still read when `/etc/pupitre/config.json` does not exist.

### What the keys show

- VM keys show an icon, a label and the state, by colour and by a badge in
  the top right corner (so it reads without telling red from green): dark
  red with a square when off, green with a play triangle when running (CPU
  and uptime, with a CPU bar), orange with moving stripes and a spinning
  arc while busy (starting, stopping, rebooting... with the time it has
  taken: "starting 12s"; during our own shut down a bar fills towards
  `shutdown_timeout`), purple with a padlock while locked (backup,
  snapshot...), and red with "!" after an error. The selected VM turns blue
  with a white border and keeps its badge.
- Errors stay until acknowledged: a failed action ("timeout", "changed",
  "no memory"...) and a crash ("crashed 19:02") pulse on the VM's key until
  it is tapped. That tap only acknowledges (it never selects or acts); the
  next selects. A crash is a running VM that stopped with no job of
  pupitre's and no Proxmox task, and whose QEMU process the kernel log shows
  being killed (OOM) or crashing (segfault). A guest that powers itself off
  looks the same to Proxmox otherwise, so it is not an error: the key just
  goes off with a "guest off 19:02" note for 30 minutes.
- VMs (`vms`, in order) fill the `vm_slots` keys page by page; with
  `vms_auto` the host's other VMs follow, with an icon guessed from their
  name and tags. Free places on a part-filled page show a grey VM outline.
- While no VM is selected, the fourth column (`actions`) shows what
  `actions_idle` says: by default up, page (how many VMs are running out of
  how many, the RAM they were given, the clock, and a dot per page) and
  down. Up and down turn pages and wrap around. Stats (`clock`, `vms`,
  `net`...) can go there instead.
- Tapping a VM selects it (blue) for `select_seconds`; the fourth column
  then offers, in full colour with the VM's name on top, start (green, a
  tap), shut down (amber) and restart (blue), short holds of 0.6 s, and
  force stop (dark red with hazard stripes, a hold of `hold_seconds`); a
  white "HOLD" pill gives the hold time, and holds that cannot be undone
  (force stop, switch, start anyway) fill a red bar. Actions that do not
  apply are greyed. When running VMs hold the devices it needs, start
  becomes switch, a hold that names them ("stop Windows, Organ"); if they
  are no longer exactly those when the hold completes, nothing happens and
  the key says "changed". During a switch, force stop names the VMs it
  would stop. A locked VM that runs offers only force stop. Tap the VM again
  to cancel.
- Because the action keys are page keys until a VM is selected, a tap on
  them less than 400 ms after the selection, or a press that began before
  it, does nothing; and a key acts only on what it showed when it went down
  (if the VM changed state meanwhile, the press does nothing).
- `hold_seconds` is at least 0.5, `select_seconds` at least 2 and
  `shutdown_timeout` at least 10; smaller values are raised (and logged). If
  the config cannot be loaded, key 0 shows "config error" until it can.
- The last column shows the host's CPU, RAM and temperature on steel blue;
  a stat turns amber when high and pulses red when critical. Tap CPU or RAM
  for a history graph; tap the temperature (here or in the action column)
  to step through the sensors (CPU, CCDs, NVMe drives, DIMMs, NIC; which one
  shows top right, as "2/8"). `net`, `zfs`, `vms`, `uptime` and `clock` are
  also available, on any key.
- While a VM is selected, the `cpu`, `ram` and `temp` keys show that VM
  instead (on darker blue, its name on top): its CPU with a history, its
  resident memory against what it was given, and its uptime or lock with
  its last backup (from single-VM vzdump tasks only; a backup job of
  several VMs does not name them). They go back to the host when the
  selection ends.
- A sensor above its critical temperature (the temperature key jumps to
  it) or a ZFS pool that is not ONLINE pulses its key, and wakes a dimmed
  deck once when it starts; so does a VM crash. Alerts never act.
- The host comes first in the VM list, with the Proxmox logo, its CPU and
  uptime (`"host_key": false` hides it). Tap it to select it: the action
  column then offers power off, reboot and "BIOS setup" (reboot into the
  UEFI firmware setup, offered only when the firmware supports it). Each is a
  hold of at least 3 s (twice `hold_seconds` if longer) whose label says how
  many VMs are running; Proxmox shuts the VMs down as the host goes down.
  Taps never act. Set `"host_power": false` to turn this off.
- The RAM key shows the memory type and the speed it runs at in its header
  ("DDR5 6000"), read from the SMBIOS table at start (so an XMP/EXPO profile
  shows).
- Icons: any built-in name (`sdtool icons` shows them) plus `arch`,
  `windows`, `android` and `zeetim` from `tile/brands`.

Deploy (build on the build host, then install on the Proxmox host):

```sh
rsync -a --delete --exclude '.git/' --exclude '/.crush/' ./ <build-host>:pupitre/
ssh <build-host> 'cd pupitre && go test ./... && CGO_ENABLED=0 go build -trimpath -ldflags=-s -o pupitre ./cmd/pupitre'
scp -3 <build-host>:pupitre/pupitre root@<pve-host>:/usr/local/bin/pupitre.new
scp deploy/pupitre.service root@<pve-host>:/etc/systemd/system/
ssh root@<pve-host> 'mv /usr/local/bin/pupitre.new /usr/local/bin/pupitre && systemctl daemon-reload && systemctl enable pupitre && systemctl restart pupitre'
```

The first time, copy `deploy/pupitre.json` to `/etc/pupitre/config.json` and
edit it.

Preview a config without a deck: `pupitre -config deploy/pupitre.json -preview out.png [-select 105] [-page 2]`
(run on pve2, where the VM state lives).

## Web preview

`pupitre -web addr` also shows the deck in a browser, live, and its keys can
be pressed there (mouse, touch, or the keyboard: rows `12345`, `qwert`,
`asdfg`, `zxcvb`), so taps, holds, double taps, pages and actions behave as
on the hardware. Without a deck it runs on the simulated one alone
(`-model mk2`, `xl`, `mini` or `neo`) and switches to the deck once one can
be opened. `-fake` replaces Proxmox by nine simulated VMs in a temporary
directory (starts take 2 s, shutdowns 4 s, restarts 5 s;
`PUPITRE_FAKE_FAIL=start` makes starts fail, `PUPITRE_FAKE_FAIL=shutdown`
makes shutdowns time out); host stats stay real.

```sh
go run ./cmd/pupitre -web 127.0.0.1:8080 -fake -config deploy/pupitre.json
# then open http://localhost:8080
```

On pve2, `pupitre -web 127.0.0.1:8080` mirrors the physical deck: images go
to both, and a key is down while it is down on either. The page gives
control of the VMs to anyone who can reach the port, so bind it to
127.0.0.1 and use an SSH tunnel (`ssh -L 8080:127.0.0.1:8080 root@pve2`)
rather than `:8080`. `-web` is off by default.

For scripts: `GET /model`, `GET /state`, `GET /snapshot.png` (the whole
grid), `POST /press?key=N&down=1` (or `down=0`) and `POST /release`.
