// Package setup connects a new phone to this computer: over the cable, then over Tailscale.
package setup

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/amfi"
	"github.com/danielpaulus/go-ios/ios/imagemounter"
	"github.com/danielpaulus/go-ios/ios/tunnel"
	"github.com/google/uuid"

	"github.com/nicorobinreal/airswipe/daemon/internal/fault"
	"github.com/nicorobinreal/airswipe/daemon/internal/phone"
	"github.com/nicorobinreal/airswipe/daemon/internal/registry"
)

// USBPhone is a phone on the cable.
type USBPhone struct {
	UDID          string `json:"udid"`
	Name          string `json:"name,omitempty"`
	IOS           string `json:"ios,omitempty"`
	Trusted       bool   `json:"trusted"` // the phone trusts this computer
	Locked        bool   `json:"locked"`
	DeveloperMode bool   `json:"developer_mode"`
}

// List returns the phones on the cable. The rest of an untrusted phone's fields are unknown.
func List() ([]USBPhone, error) {
	all, err := phone.Cable()
	if err != nil {
		return nil, err
	}
	out := []USBPhone{}
	for _, d := range all {
		out = append(out, describe(d))
	}
	return out, nil
}

func describe(d ios.DeviceEntry) USBPhone {
	p := USBPhone{UDID: d.Properties.SerialNumber}
	values, err := ios.GetValuesPlist(d)
	if err != nil {
		return p // not trusted yet, or restarting
	}
	p.Trusted = true
	p.Name, _ = values["DeviceName"].(string)
	p.IOS, _ = values["ProductVersion"].(string)
	p.Locked, _ = values["PasswordProtected"].(bool)
	p.DeveloperMode, _ = imagemounter.IsDevModeEnabled(d)
	return p
}

func find(udid string) (ios.DeviceEntry, error) {
	all, err := phone.Cable()
	if err != nil {
		return ios.DeviceEntry{}, err
	}
	for _, d := range all {
		if d.Properties.SerialNumber == udid {
			return d, nil
		}
	}
	return ios.DeviceEntry{}, fault.New(fault.Unreachable, "the phone isn't on the cable", "plug it in")
}

// RevealDeveloperMode makes the Developer Mode switch appear in Settings.
func RevealDeveloperMode(udid string) error {
	d, err := find(udid)
	if err != nil {
		return err
	}
	c, err := amfi.New(d)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.RevealDevMode()
}

// Pair makes a new key, registers it on the phone over the cable and saves it. It keeps the
// identifier of an earlier record, so the phone replaces that key and its copies stop working.
func Pair(ctx context.Context, reg registry.Registry, udid string) error {
	d, err := find(udid)
	if err != nil {
		return err
	}
	rec := phone.Record{HostIdentifier: strings.ToUpper(uuid.New().String()), UDID: udid}
	if old, err := phone.LoadRecord(reg.PairingPath(registry.Device{UDID: udid})); err == nil {
		rec.HostIdentifier = old.HostIdentifier
	}
	name, _ := os.Hostname()
	// Saved only once the phone has accepted it, so a failure keeps the old record.
	if rec.HostPrivateKey, err = pair(ctx, d, rec.HostIdentifier, name); err != nil {
		return err
	}
	return phone.SaveRecord(reg.PairingPath(registry.Device{UDID: udid}), rec)
}

// pair registers a new key for the identifier on the phone, and returns the key.
func pair(ctx context.Context, d ios.DeviceEntry, identifier, name string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	conn, err := ios.ConnectToService(d, tunnel.PairService)
	if err != nil {
		return nil, fmt.Errorf("open the pairing service: %w", err)
	}
	defer conn.Close()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	err = tunnel.Pair(ctx, conn.Conn(), tunnel.HostIdentity{Identifier: identifier, PrivateKey: key}, name, nil)
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return nil, fault.New(fault.NeedsHuman, "the phone did not answer the pairing request within 60 seconds", "keep the phone unlocked and check for a prompt. If none appears, see the USB pairing fallback in daemon/README.md")
	}
	if err != nil {
		return nil, err
	}
	return key, nil
}

// Save adds the phone to this computer's phones, or renames it. Remote access stays as it is.
func Save(reg registry.Registry, udid, alias string) (registry.Device, error) {
	all, err := reg.List()
	if err != nil {
		return registry.Device{}, err
	}
	d := registry.Device{UDID: udid, Port: registry.PairingPort}
	for _, known := range all {
		if known.UDID == udid {
			d = known
		}
	}
	d.Alias = alias
	return d, reg.Save(d)
}
