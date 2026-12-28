package device

import (
	"context"
	"fmt"
	"time"

	"github.com/nicorobinreal/airswipe/daemon/internal/apple"
	"github.com/nicorobinreal/airswipe/daemon/internal/fault"
)

// Install signs the airswipe app with the Apple account of this computer and installs it, and the
// developer disk image if that is missing. It uses the cable if the phone is on it.
func (d *Device) Install(ctx context.Context, s signer, connect connector, newProfile bool, emit func(Event)) error {
	if d.info.ExternalProfile != "" {
		return fault.New(fault.NotConfigured, "external signing is enabled", "install the signed IPA yourself or unset AIRSWIPE_EXTERNAL_IPA and restart the service")
	}
	select {
	case d.op <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-d.op }()
	d.finishEnding()
	d.mu.Lock()
	up := d.cur != nil
	d.mu.Unlock()
	if up { // installing would end the app
		return fault.New(fault.Busy, "the phone is in use", "run `airswipe wda down`, then try again")
	}
	step := func(name string, limit time.Duration, f func(context.Context) (string, bool, error)) error {
		emit(Event{Step: name, Status: "start"})
		start := time.Now()
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		detail, skipped, err := f(ctx)
		e := Event{Step: name, Status: "ok", MS: time.Since(start).Milliseconds(), Detail: detail}
		if skipped {
			e.Status = "skip"
		}
		if err != nil {
			e.Status, e.Error = "fail", fault.At(name, err)
			err = e.Error
		}
		emit(e)
		d.log.Info("install step", "step", name, "status", e.Status, "ms", e.MS)
		return err
	}

	pin, err := s.Pin()
	if err != nil {
		return err
	}
	l, err := connect(ctx, d.info, step)
	if err != nil {
		return err
	}
	defer l.Close()
	// Another computer may be using the app.
	var lock lease
	if err := step("lock", 60*time.Second, func(ctx context.Context) (_ string, _ bool, err error) {
		lock, err = l.AcquireLock(ctx, false)
		return "", false, err
	}); err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	if err := step("check", 20*time.Second, func(ctx context.Context) (string, bool, error) {
		if locked, err := l.Locked(ctx); err == nil && locked {
			return "", false, lockedError()
		}
		pins, err := l.AirswipePins(ctx)
		if err != nil {
			return "", false, err
		}
		if err := refuseNewer(pins, pin); err != nil {
			return "", false, err
		}
		if installed, ok := pins[d.info.WDABundleID]; ok {
			return fmt.Sprintf("the phone has version %d", installed), false, nil
		}
		return "not installed yet", false, nil
	}); err != nil {
		return err
	}
	var app apple.Signed
	if err := step("sign", 120*time.Second, func(ctx context.Context) (string, bool, error) {
		var err error
		if app, err = s.Sign(ctx, d.info.UDID, newProfile); err != nil {
			return "", false, err
		}
		detail := fmt.Sprintf("version %d, valid until %s", app.Pin, app.Expires.Local().Format("2006-01-02 15:04"))
		if app.NewProfile != "" {
			detail += "; new profile, as " + app.NewProfile
		}
		return detail, app.Reused, nil
	}); err != nil {
		return err
	}
	if app.Warning != "" {
		emit(Event{Step: "sign", Status: "info", Detail: app.Warning})
	}
	if err := step("install", 180*time.Second, func(ctx context.Context) (string, bool, error) {
		return "", false, l.Install(ctx, app.File)
	}); err != nil {
		return err
	}
	return step("ddi", 120*time.Second, l.PrepareImage)
}

// Open opens the airswipe app on the phone, as a tap on its icon does. That shows whether iOS lets
// it run: after the first installation, a person has to trust the developer.
func (d *Device) Open(ctx context.Context, connect connector) error {
	return d.briefly(ctx, connect, func(context.Context, link) error { return nil }, func(ctx context.Context, l link) error {
		if locked, err := l.Locked(ctx); err == nil && locked {
			return lockedError()
		}
		return l.Launch(withTimeout(ctx, 20*time.Second), d.info.WDABundleID)
	})
}

// FixLag clears the touch listeners that iOS keeps from earlier tests, which make the phone slow. It
// reports whether there was something to clear.
func (d *Device) FixLag(ctx context.Context, connect connector) (cleared bool, err error) {
	end := func(ctx context.Context, l link) (err error) {
		cleared, err = l.EndOverlay(withTimeout(ctx, 10*time.Second))
		return err
	}
	err = d.briefly(ctx, connect, end, func(ctx context.Context, l link) error {
		if _, _, err := l.PrepareImage(ctx); err != nil { // it has the service that ends apps
			return err
		}
		return end(ctx, l)
	})
	return cleared, err
}

// briefly calls up with the phone if this computer controls it now. Otherwise it takes the phone,
// calls down and releases it.
func (d *Device) briefly(ctx context.Context, connect connector, up, down func(context.Context, link) error) error {
	select {
	case d.op <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-d.op }()
	d.finishEnding()
	d.mu.Lock()
	a := d.cur
	d.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	if a != nil {
		return up(ctx, a.link)
	}
	l, err := connect(ctx, d.info, func(name string, limit time.Duration, f func(context.Context) (string, bool, error)) error {
		ctx, cancel := context.WithTimeout(ctx, limit)
		defer cancel()
		_, _, err := f(ctx)
		return err
	})
	if err != nil {
		return err
	}
	defer l.Close()
	lock, err := l.AcquireLock(ctx, false)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return down(ctx, l)
}
