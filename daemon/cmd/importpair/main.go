// Command importpair links a phone with an existing idevice_pair remote pairing.
package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/danielpaulus/go-ios/ios"
	"github.com/danielpaulus/go-ios/ios/tunnel"
	"github.com/google/uuid"
	"howett.net/plist"

	"github.com/nicorobinreal/airswipe/daemon/internal/config"
	"github.com/nicorobinreal/airswipe/daemon/internal/phone"
	"github.com/nicorobinreal/airswipe/daemon/internal/registry"
	"github.com/nicorobinreal/airswipe/daemon/internal/setup"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: importpair <private remote pairing plist>")
		os.Exit(2)
	}
	if err := run(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Verified over USB and linked over Tailscale.")
}

func run(path string) error {
	paths, err := config.DefaultPaths()
	if err != nil {
		return err
	}
	cfg, err := config.Load(paths.Config)
	if err != nil {
		return err
	}
	if cfg.Master != "" {
		return errors.New("run importpair on the master")
	}
	reg := registry.Registry{Dir: paths.Data}
	phones, err := setup.List()
	if err != nil {
		return err
	}
	if len(phones) != 1 || !phones[0].Trusted || phones[0].Locked || !phones[0].DeveloperMode || !registry.ValidUDID(phones[0].UDID) {
		return errors.New("connect exactly one trusted, unlocked iPhone with Developer Mode enabled over USB")
	}
	id := phones[0].UDID
	all, err := reg.List()
	if err != nil {
		return err
	}
	var alias string
	for _, d := range all {
		if d.UDID == id {
			if d.Remote() {
				return errors.New("this phone already has remote access configured")
			}
			alias = d.Alias
		}
	}
	rec, err := readExport(path, id)
	if err != nil {
		return err
	}
	if err := verify(rec); err != nil {
		return err
	}
	if err := saveNew(reg.PairingPath(registry.Device{UDID: id}), rec); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if _, err := setup.Link(ctx, cfg, reg, id, alias); err != nil {
		return fmt.Errorf("record saved, but linking failed (retry linking with device onboard --remote): %w", err)
	}
	return nil
}

func verify(rec phone.Record) error {
	entries, err := phone.Cable()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Properties.SerialNumber != rec.UDID {
			continue
		}
		conn, err := ios.ConnectToService(entry, tunnel.PairService)
		if err != nil {
			return err
		}
		defer conn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := tunnel.Verify(ctx, conn.Conn(), tunnel.HostIdentity{Identifier: rec.HostIdentifier, PrivateKey: rec.HostPrivateKey}); err != nil {
			return errors.New("USB verification failed, no pairing record saved")
		}
		return nil
	}
	return errors.New("phone disconnected before verification")
}

type export struct {
	Identifier string `plist:"identifier"`
	Private    []byte `plist:"private_key"`
	Public     []byte `plist:"public_key"`
}

func readExport(path, id string) (phone.Record, error) {
	var zero phone.Record
	info, err := os.Lstat(path)
	if err != nil {
		return zero, err
	}
	if !info.Mode().IsRegular() {
		return zero, errors.New("expected a regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return zero, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return zero, err
	}
	if !os.SameFile(info, opened) || opened.Mode().Perm()&0077 != 0 {
		return zero, errors.New("use a private file (chmod 600)")
	}
	const limit = 64 << 10
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) > limit {
		return zero, errors.New("cannot read remote pairing export or file exceeds 64 KiB")
	}
	var x export
	if _, err := plist.Unmarshal(raw, &x); err != nil {
		return zero, errors.New("invalid pairing plist")
	}
	if _, err := uuid.Parse(x.Identifier); err != nil || len(x.Private) != ed25519.SeedSize || !bytes.Equal(x.Public, ed25519.NewKeyFromSeed(x.Private).Public().(ed25519.PublicKey)) {
		return zero, errors.New("invalid remote pairing identity or mismatched keys")
	}
	return phone.Record{HostIdentifier: x.Identifier, HostPrivateKey: x.Private, UDID: id}, nil
}

// Publish the complete record atomically without replacing an existing key.
func saveNew(path string, rec phone.Record) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".import-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	file := filepath.Join(tmp, "record")
	defer os.Remove(file)
	if err := phone.SaveRecord(file, rec); err != nil {
		return err
	}
	if err := os.Link(file, path); errors.Is(err, os.ErrExist) {
		return errors.New("refusing to overwrite an existing pairing record")
	} else {
		return err
	}
}
