# USB pairing timeout fallback (source builds)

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
