package main

import (
	"bytes"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"howett.net/plist"

	"github.com/nicorobinreal/airswipe/daemon/internal/phone"
)

func TestImport(t *testing.T) {
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.New().String()
	for _, format := range []int{plist.XMLFormat, plist.BinaryFormat} {
		dir := t.TempDir()
		in := filepath.Join(dir, "export.plist")
		out := filepath.Join(dir, "pairing", "phone.json")
		raw, err := plist.Marshal(map[string]any{"identifier": id, "private_key": private.Seed(), "public_key": []byte(public), "alt_irk": make([]byte, 16)}, format)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(in, raw, 0600); err != nil {
			t.Fatal(err)
		}
		rec, err := readExport(in, "phone")
		if err != nil {
			t.Fatal(err)
		}
		if err := saveNew(out, rec); err != nil {
			t.Fatal(err)
		}
		rec.HostIdentifier = "replacement"
		if err := saveNew(out, rec); err == nil {
			t.Fatal("replaced existing record")
		}
		got, err := phone.LoadRecord(out)
		if err != nil || got.UDID != "phone" || got.HostIdentifier != id || !bytes.Equal(got.HostPrivateKey, private.Seed()) {
			t.Fatal("record did not round trip")
		}
		if err := os.Chmod(in, 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := readExport(in, "phone"); err == nil {
			t.Fatal("accepted public file")
		}
	}
}

func TestBadExport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "export")
	bad, err := plist.Marshal(export{Identifier: uuid.New().String(), Private: make([]byte, 32), Public: make([]byte, 32)}, plist.XMLFormat)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range [][]byte{bad, []byte("invalid"), make([]byte, 65537)} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readExport(path, "phone"); err == nil {
			t.Fatal("accepted invalid file")
		}
	}
}
