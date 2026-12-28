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

### Already installed a development-signed Airswipe app?

For a dedicated service, set `AIRSWIPE_EXTERNAL_IPA` in the service environment
to the absolute path of the trusted signed IPA you installed. Restart the
service. Keep that file private and available. This overrides the bundle ID
for **all phones on this service**. Use it only if they share that IPA and
profile. Pairing, remote linking and Developer Mode are still required.

Each new session checks the installed AirswipePin against the IPA and this
release, and checks the profile UUID, device, app identifier and renewal
window on the phone. These are metadata checks. iOS verifies the signature.
No Apple login is needed for this step. Install and renew externally, replace
the file and restart the service after updates. Unset the variable and
restart to return to managed signing.
