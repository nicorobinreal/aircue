package device

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nicorobinreal/airswipe/daemon/internal/apple"
	"github.com/nicorobinreal/airswipe/daemon/internal/fault"
	"github.com/nicorobinreal/airswipe/daemon/internal/phone"
	"github.com/nicorobinreal/airswipe/daemon/internal/registry"
)

type signedPhone struct {
	pins    map[string]int
	refuses bool // new profiles
	did     string
}

func (p *signedPhone) AirswipePins(context.Context) (map[string]int, error) { return p.pins, nil }
func (p *signedPhone) Profiles(context.Context) ([]phone.Profile, error)    { return nil, nil }
func (p *signedPhone) Install(context.Context, string) error                { p.did += "app "; return nil }
func (p *signedPhone) InstallProfile(context.Context, []byte) error {
	if p.refuses {
		return errors.New("refused")
	}
	p.did += "profile "
	return nil
}

type fitSigner struct {
	fit     apple.Fit
	expires time.Time
	err     error
	signed  bool
}

func (*fitSigner) Pin() (int, error) { return 5, nil }
func (s *fitSigner) Sign(context.Context, string, bool) (apple.Signed, error) {
	s.signed = true
	return apple.Signed{SignedApp: phone.SignedApp{Expires: s.expires}, Warning: "offline"}, s.err
}
func (s *fitSigner) Fit([]phone.Profile, string) (apple.Fit, error) { return s.fit, nil }

func TestPrepareSigned(t *testing.T) {
	now := time.Now()
	soon, later := now.Add(24*time.Hour), now.Add(7*24*time.Hour)
	have := func(pin int) map[string]int { return map[string]int{"id": pin} }
	for name, c := range map[string]struct {
		pins    map[string]int
		fit     apple.Fit
		err     error
		expires time.Time
		refuses bool
		did     string
		signs   bool
		note    bool
		code    fault.Code
	}{
		"fine":                         {pins: have(5), fit: apple.Fit{Until: later, Good: true, Same: true}, note: true},
		"missing":                      {did: "app ", signs: true, note: true},
		"only another account's":       {pins: map[string]int{"other": 5}, did: "app ", signs: true, note: true},
		"older":                        {pins: have(4), did: "app ", signs: true, note: true},
		"newer":                        {pins: have(6), code: fault.VersionMismatch},
		"newer from another account":   {pins: map[string]int{"id": 5, "other": 6}, code: fault.VersionMismatch},
		"expired":                      {pins: have(5), fit: apple.Fit{Same: true}, did: "profile ", signs: true, note: true},
		"ends soon":                    {pins: have(5), fit: apple.Fit{Until: soon, Same: true}, did: "profile ", signs: true, note: true},
		"ends soon, Apple unreachable": {pins: have(5), fit: apple.Fit{Until: soon, Same: true}, err: errors.New("x"), signs: true},
		"ends soon, only the old one":  {pins: have(5), fit: apple.Fit{Until: soon, Same: true}, expires: soon, signs: true},
		"expired, Apple unreachable":   {pins: have(5), fit: apple.Fit{Same: true}, err: errors.New("x"), signs: true, code: fault.Internal},
		"new certificate":              {pins: have(5), did: "app ", signs: true, note: true},
		"profile refused":              {pins: have(5), fit: apple.Fit{Same: true}, refuses: true, did: "app ", signs: true, note: true},
	} {
		t.Run(name, func(t *testing.T) {
			if c.expires.IsZero() {
				c.expires = later
			}
			p, s, note := &signedPhone{pins: c.pins, refuses: c.refuses}, &fitSigner{fit: c.fit, expires: c.expires, err: c.err}, ""
			_, skipped, err := prepareSigned(t.Context(), p, s, registry.Device{UDID: "U", WDABundleID: "id"}, func(n string) { note = n })
			if (err != nil) != (c.code != "") || err != nil && fault.From(err).Code != c.code {
				t.Fatalf("got error %v", err)
			}
			if p.did != c.did || s.signed != c.signs || (note != "") != c.note || err == nil && skipped != (c.did == "") {
				t.Errorf("did %q, signed %v, note %q, skipped %v", p.did, s.signed, note, skipped)
			}
			if note != "" && !knownSigned(note, "id", 5) {
				t.Errorf("the next start doesn't trust %q", note)
			}
		})
	}
}

func TestKnownSigned(t *testing.T) {
	note := signedNote("id", 5, time.Now().Add(5*24*time.Hour))
	for name, got := range map[string]bool{
		"other version": knownSigned(note, "id", 6),
		"other account": knownSigned(note, "id2", 5),
		"ends soon":     knownSigned(signedNote("id", 5, time.Now().Add(time.Hour)), "id", 5),
		"from before":   knownSigned("20261222150832", "id", 5),
		"nothing":       knownSigned("", "id", 5),
	} {
		if got {
			t.Errorf("%s: trusted", name)
		}
	}
}

type externalPhone struct {
	signedPhone
	profiles []phone.Profile
}

func (p *externalPhone) Profiles(context.Context) ([]phone.Profile, error) { return p.profiles, nil }

func TestExternalSigning(t *testing.T) {
	for _, c := range []struct {
		name, appID, profile, device string
		pin                          int
		valid                        bool
	}{
		{"exact", "TEAM.org.example.runner", "profile", "phone", 5, true},
		{"wildcard", "TEAM.*", "profile", "phone", 5, true},
		{"prefix", "TEAM.org.example.*", "profile", "phone", 5, true},
		{"different app", "TEAM.org.other.*", "profile", "phone", 5, false},
		{"different profile", "TEAM.*", "other", "phone", 5, false},
		{"different device", "TEAM.*", "profile", "other", 5, false},
		{"older app", "TEAM.*", "profile", "phone", 4, false},
		{"missing app", "TEAM.*", "profile", "phone", 0, false},
		{"expired", "TEAM.*", "profile", "phone", 5, false},
		{"wrong IPA", "TEAM.*", "profile", "phone", 5, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := registry.Device{UDID: "phone", WDABundleID: "org.example.runner", ExternalProfile: "profile", ExternalPin: 5}
			profile := phone.Profile{UUID: c.profile, ProvisionedDevices: []string{c.device}, ExpirationDate: time.Now().Add(30 * 24 * time.Hour)}
			profile.Entitlements.AppID = c.appID
			if c.name == "expired" {
				profile.ExpirationDate = time.Now().Add(-time.Hour)
			}
			if c.name == "wrong IPA" {
				d.ExternalPin = 4
			}
			p := &externalPhone{profiles: []phone.Profile{profile}}
			p.pins = map[string]int{d.WDABundleID: c.pin}
			s := &fitSigner{}
			_, skip, err := prepareSigned(t.Context(), p, s, d, func(string) { t.Fatal("cached external app") })
			if (err == nil) != c.valid || skip != c.valid || s.signed || p.did != "" {
				t.Fatalf("skip=%v error=%v signed=%v installed=%q", skip, err, s.signed, p.did)
			}
		})
	}
}
