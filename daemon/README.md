# daemon

Run `../go-ios/setup.sh` once, then `go test ./...`.

- `internal/phone`: tunnel to the phone and the lock between computers
- `internal/wda`: start WDA and send it requests
- `internal/device`: one controller per phone: start, stop, idle release, and the checks on every
  request to WDA (locked phone, blocked apps)
- `internal/server`: the HTTP API on a Unix socket
- `internal/config`, `registry`, `network`, `fault`: settings, known phones, Tailscale, error codes
- `internal/parts`: the phone app and `airswipe-apple`, which are inside the program and unpacked in
  the cache folder. `cli/build.sh` puts them there; without them everything else works
- `internal/registry/upgrade.go`: changes the data folder of older versions, when the service starts
- `cmd/airswiped`: the background service
- `cmd/phonecheck`: hardware test. Connects, locks, starts WDA, takes a screenshot (never
  saved), stops and releases

```sh
go build ./cmd/phonecheck
./phonecheck -host <phone Tailscale IP> -record <pairing record.json> -bundle <WDA bundle ID>
```

The phone must be unlocked and on Wi-Fi, with the developer disk image mounted and WDA installed.

## Running the service by hand

Normally `airswipe` (see `../cli`) starts it, and `airswipe device onboard` adds phones.

```sh
go build ./cmd/airswiped && ./airswiped &
S=/tmp/airswipe-$(id -u)/d.sock
curl --unix-socket $S -X POST http://x/v1/devices/<name>/up
curl --unix-socket $S http://x/d/<name>/screenshot
curl --unix-socket $S -X POST http://x/v1/devices/<name>/down
```

### USB pairing timeout fallback (source builds)

If a trusted, unlocked phone repeatedly times out while pairing, you can
import a remote pairing plist you generated and validated yourself with
idevice_pair (1.2.0 format). This is a developer access key. Keep the export
private, outside the checkout. Never attach it to an issue. Existing Airswipe
sharing settings also apply to imported records.

On the master, connect only that phone over USB, enable Developer Mode,
unlock it and connect Tailscale on Wi-Fi. With the daemon's Go dependencies
prepared, run from the daemon directory, using the same AIRSWIPE_DATA and
AIRSWIPE_CONFIG as your service:

```sh
chmod 600 /private/path/remote.plist
go run ./cmd/importpair /private/path/remote.plist
```

This checks the identity against the phone over USB before saving, refuses
to replace existing records and tries the usual Tailscale link. If linking
fails after saving, the verified record remains. Standard managed onboarding
(`airswipe device onboard --remote`, without `--new-key`) tries linking
before pairing again and includes an app install. The importer itself
doesn't install or sign the app.
