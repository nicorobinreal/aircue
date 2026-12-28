package device

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/nicorobinreal/airswipe/daemon/internal/apple"
	"github.com/nicorobinreal/airswipe/daemon/internal/fault"
	"github.com/nicorobinreal/airswipe/daemon/internal/network"
	"github.com/nicorobinreal/airswipe/daemon/internal/phone"
	"github.com/nicorobinreal/airswipe/daemon/internal/registry"
)

// Check is one line of a doctor report.
type Check struct {
	Name   string     `json:"name"`
	Status string     `json:"status"` // ok, warn or fail
	Detail string     `json:"detail,omitempty"`
	Fix    string     `json:"fix,omitempty"`
	Code   fault.Code `json:"code,omitempty"` // why it failed
}

func failed(name string, err error) Check {
	e := fault.From(err)
	return Check{Name: name, Status: "fail", Detail: e.Message, Fix: e.Fix, Code: e.Code}
}

// Inspection is what doctor reads from the phone.
type Inspection struct {
	ImageMounted bool
	DevModeOff   bool // false if the phone didn't say
	Pin          int  // version of the airswipe app on the phone; 0 if it isn't installed
	Ours         int  // the version here
	AppErr       error
	LockTaken    bool
	LockOwner    string
	LockErr      error
}

func (l *phoneLink) Inspect(ctx context.Context) Inspection {
	i := Inspection{ImageMounted: l.DiskImageMounted()}
	on, err := l.DeveloperMode(withTimeout(ctx, 10*time.Second))
	i.DevModeOff = err == nil && !on
	if i.Ours, i.AppErr = l.signer.Pin(); i.AppErr == nil {
		var pins map[string]int
		if pins, i.AppErr = l.AirswipePins(ctx); i.AppErr == nil {
			i.Pin, i.AppErr = pins[l.dev.WDABundleID], refuseNewer(pins, i.Ours)
			if i.AppErr == nil && l.dev.ExternalProfile != "" {
				i.AppErr = checkExternal(ctx, l, l.dev, i.Ours, pins)
			}
		}
	}
	var owner *phone.Owner
	i.LockTaken, owner, i.LockErr = l.LockHolder(ctx)
	if owner != nil {
		i.LockOwner = owner.Host
	}
	return i
}

// Doctor checks everything that up needs. It changes nothing on the phone.
func (d *Device) Doctor(ctx context.Context) []Check {
	if !d.info.Remote() {
		return []Check{{Name: "remote", Status: "ok", Detail: "off: the phone only has the app"}, d.signingStatus()}
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	checks := tailscaleChecks(ctx, d.info)

	d.mu.Lock()
	a := d.cur
	d.mu.Unlock()
	var l link
	if a != nil {
		l = a.link
		checks = append(checks, Check{Name: "connection", Status: "ok", Detail: "WDA is running"})
	} else {
		select {
		case d.op <- struct{}{}:
		case <-ctx.Done():
			return append(checks, failed("connection", fault.New(fault.Busy, "the phone is being started or stopped", "try again")))
		}
		defer func() { <-d.op }()
		d.finishEnding()
		start := time.Now()
		var err error
		l, err = d.connect(ctx, d.info, func(name string, limit time.Duration, f func(context.Context) (string, bool, error)) error {
			ctx, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			_, _, err := f(ctx)
			return err
		})
		if err != nil {
			return append(checks, failed("connection", err), d.signingStatus())
		}
		defer l.Close()
		checks = append(checks, Check{Name: "connection", Status: "ok", Detail: fmt.Sprintf("%d ms", time.Since(start).Milliseconds())})
	}

	locked, err := l.Locked(ctx)
	switch {
	case err != nil:
		checks = append(checks, failed("unlocked", err))
	case locked:
		checks = append(checks, failed("unlocked", lockedError()))
	default:
		checks = append(checks, Check{Name: "unlocked", Status: "ok"})
	}

	i := l.Inspect(ctx)
	switch {
	case i.LockErr != nil:
		checks = append(checks, failed("lock", i.LockErr))
	case i.LockTaken && a != nil:
		checks = append(checks, Check{Name: "lock", Status: "ok", Detail: "held by this computer"})
	case i.LockTaken:
		who := i.LockOwner
		if who == "" {
			who = "an unknown computer"
		}
		checks = append(checks, Check{Name: "lock", Status: "warn", Detail: "held by " + who, Code: fault.Busy, Fix: "wait until it is done; after a crash the phone frees the lock in about 30 s"})
	default:
		checks = append(checks, Check{Name: "lock", Status: "ok", Detail: "free"})
	}

	if i.DevModeOff {
		checks = append(checks, failed("developer mode", developerModeError()))
	}
	image := Check{Name: "disk image", Status: "ok", Detail: "mounted"}
	if !i.ImageMounted {
		image.Detail = "not mounted; the next start installs it"
		if _, err := os.Stat(filepath.Join(d.cfg.ImageDir, "BuildManifest.plist")); err != nil && d.cfg.ImageDir != "" {
			image = Check{Name: "disk image", Status: "fail", Detail: "not mounted, and there is no image in " + d.cfg.ImageDir, Fix: "run `airswipe config unset image_dir`", Code: fault.NotConfigured}
		}
	}
	checks = append(checks, image)
	app := Check{Name: "app", Status: "ok", Detail: fmt.Sprintf("version %d", i.Pin)}
	switch {
	case i.AppErr != nil:
		app = failed("app", i.AppErr)
	case i.Pin == 0:
		app.Detail = "not installed; the next start installs it"
	case i.Pin != i.Ours:
		app.Detail += fmt.Sprintf("; the next start installs version %d", i.Ours)
	}
	return append(checks, app, d.signingStatus())
}

func tailscaleChecks(ctx context.Context, info registry.Device) []Check {
	status, err := network.ReadStatus(ctx)
	if err != nil {
		return []Check{failed("tailscale", fault.New(fault.NotConfigured, err.Error(), "start Tailscale and sign in"))}
	}
	p, ok := status.Find(info)
	switch {
	case !ok:
		return []Check{{Name: "tailscale", Status: "warn", Detail: "the phone isn't in this computer's Tailscale list", Fix: "check the Tailscale app on the phone, and the access rules"}}
	case !p.Online:
		return []Check{{Name: "tailscale", Status: "warn", Detail: "the phone is offline in Tailscale", Fix: "open the Tailscale app on the phone and connect"}}
	}
	return []Check{{Name: "tailscale", Status: "ok", Detail: "the phone is online"}}
}

// signingCheck is about signing with an Apple account. The next start renews the app itself, so only
// what a person has to renew counts.
func signingCheck(reg registry.Registry) Check {
	const month = 30 * 24 * time.Hour
	login, cert, err := apple.Expiry(reg.Dir)
	if err != nil {
		return failed("signing", err)
	}
	first, what := login, "the Apple login"
	if cert.Before(first) {
		first, what = cert, "the signing certificate"
	}
	c := Check{Name: "signing", Status: "ok", Detail: what + " is valid until " + first.Format(time.DateOnly)}
	if time.Until(first) < month {
		c.Status, c.Fix = "warn", "run `airswipe login` on the master"
	}
	if time.Now().After(first) {
		c.Status, c.Detail, c.Code = "fail", what+" expired on "+first.Format(time.DateOnly), fault.SignatureExpired
	}
	return c
}

func (d *Device) signingStatus() Check {
	if d.info.ExternalProfile != "" {
		return Check{Name: "signing", Status: "ok", Detail: "externally managed, no automatic renewal"}
	}
	return signingCheck(d.reg)
}
