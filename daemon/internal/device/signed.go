package device

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nicorobinreal/airswipe/daemon/internal/apple"
	"github.com/nicorobinreal/airswipe/daemon/internal/fault"
	"github.com/nicorobinreal/airswipe/daemon/internal/phone"
	"github.com/nicorobinreal/airswipe/daemon/internal/registry"
)

// signer signs the app for a phone. Tests replace it.
type signer interface {
	Pin() (int, error)
	Sign(ctx context.Context, udid string, newProfile bool) (apple.Signed, error)
	Fit(profiles []phone.Profile, udid string) (apple.Fit, error)
}

// appPhone is what installing the app needs from a phone.
type appPhone interface {
	AirswipePins(ctx context.Context) (map[string]int, error)
	Profiles(ctx context.Context) ([]phone.Profile, error)
	InstallProfile(ctx context.Context, raw []byte) error
	Install(ctx context.Context, file string) error
}

// prepareSigned makes sure that the phone has this computer's version of the airswipe app and a
// profile for it, with the least work: nothing, only a new profile, or an installation. save gets
// a note for knownSigned.
func prepareSigned(ctx context.Context, l appPhone, s signer, dev registry.Device, save func(string)) (detail string, skipped bool, err error) {
	pin, err := s.Pin()
	if err != nil {
		return "", false, err
	}
	pins, err := l.AirswipePins(ctx)
	if err != nil {
		return "", false, err
	}
	if err := refuseNewer(pins, pin); err != nil {
		return "", false, err
	}
	version := fmt.Sprintf("version %d", pin)
	done := func(until time.Time, detail string, skipped bool) (string, bool, error) {
		save(signedNote(dev.WDABundleID, pin, until))
		return detail, skipped, nil
	}
	onPhone := pins[dev.WDABundleID] == pin
	if dev.ExternalProfile != "" {
		if err := checkExternal(ctx, l, dev, pin, pins); err != nil {
			return "", false, err
		}
		return version + ", externally signed", true, nil
	}
	var fit apple.Fit
	if onPhone {
		// Another computer may have renewed it, so ask the phone.
		profiles, err := l.Profiles(ctx)
		if err != nil {
			return "", false, err
		}
		if fit, err = s.Fit(profiles, dev.UDID); err != nil {
			return "", false, err
		}
		if fit.Good {
			return done(fit.Until, version, true)
		}
	}
	app, err := s.Sign(ctx, dev.UDID, false)
	if err != nil {
		if time.Now().Before(fit.Until) { // works for now
			return version + "; couldn't renew it, and it stops working on " + fit.Until.Local().Format("2006-01-02 15:04") + ": " + fault.From(err).Message, true, nil
		}
		return "", false, err
	}
	if onPhone && fit.Same {
		if !app.Expires.After(fit.Until) { // it couldn't be renewed
			return version + "; " + app.Warning, true, nil
		}
		if err := l.InstallProfile(ctx, app.RawProfile); err == nil {
			return done(app.Expires, version+", renewed until "+app.Expires.Local().Format("2006-01-02 15:04"), false)
		}
		// Installing the app brings its profile too.
	}
	if err := l.Install(ctx, app.File); err != nil {
		return "", false, err
	}
	return done(app.Expires, version+", valid until "+app.Expires.Local().Format("2006-01-02 15:04"), false)
}

// refuseNewer stops an older airswipe from replacing a newer app.
func refuseNewer(pins map[string]int, pin int) error {
	for _, p := range pins {
		if p > pin {
			return fault.New(fault.VersionMismatch, fmt.Sprintf("the phone has a newer airswipe app (version %d) than this computer (version %d)", p, pin), "run `airswipe update`, then try again")
		}
	}
	return nil
}

func signedNote(bundleID string, pin int, until time.Time) string {
	return fmt.Sprintf("%s %d %s", bundleID, pin, until.UTC().Format(time.RFC3339))
}

// knownSigned reports whether the note from last time says that the phone needs nothing.
func knownSigned(note, bundleID string, pin int) bool {
	rest, ok := strings.CutPrefix(note, fmt.Sprintf("%s %d ", bundleID, pin))
	until, err := time.Parse(time.RFC3339, rest)
	return ok && err == nil && apple.StillGood(until)
}

// checkExternal only reads the phone. iOS still checks the signature at launch.
func checkExternal(ctx context.Context, l appPhone, dev registry.Device, pin int, pins map[string]int) error {
	if dev.ExternalPin != pin || pins[dev.WDABundleID] != pin {
		return fault.New(fault.VersionMismatch, "the external IPA, installed app and service must have the same AirswipePin", "install this version externally and point AIRSWIPE_EXTERNAL_IPA at that signed file")
	}
	profiles, err := l.Profiles(ctx)
	if err != nil {
		return err
	}
	for _, p := range profiles {
		if p.UUID != dev.ExternalProfile || !slices.Contains(p.ProvisionedDevices, dev.UDID) || !apple.StillGood(p.ExpirationDate) {
			continue
		}
		team, id, ok := strings.Cut(p.Entitlements.AppID, ".")
		if !ok || team == "" {
			continue
		}
		prefix, wild := strings.CutSuffix(id, "*")
		if id == dev.WDABundleID || (wild && (prefix == "" || strings.HasSuffix(prefix, ".")) && strings.HasPrefix(dev.WDABundleID, prefix)) {
			return nil
		}
	}
	return fault.New(fault.NotConfigured, "no matching external profile with enough time left on the phone", "renew and install externally, then update AIRSWIPE_EXTERNAL_IPA")
}
