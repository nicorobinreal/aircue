// Package registry reads the phones this computer knows.
package registry

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nicorobinreal/airswipe/daemon/internal/apple"
	"github.com/nicorobinreal/airswipe/daemon/internal/fault"
	"github.com/nicorobinreal/airswipe/daemon/internal/files"
	"github.com/nicorobinreal/airswipe/daemon/internal/phone"
)

// Device is devices/<udid>.json.
type Device struct {
	UDID            string `json:"udid"`
	Alias           string `json:"alias,omitempty"`
	TailscaleID     string `json:"tailscale_id,omitempty"` // stable; the IP can change
	IP              string `json:"ip,omitempty"`           // last known Tailscale IP; "" without remote access
	Port            int    `json:"port"`                   // pairing port
	WDABundleID     string `json:"-"`
	ExternalProfile string `json:"-"` // UUID from the operator's externally signed IPA
	ExternalPin     int    `json:"-"`
}

// Remote reports whether this computer can control the phone over Tailscale. Otherwise the
// phone only has the app.
func (d Device) Remote() bool { return d.IP != "" }

// PairingPort is where iPhones listen for paired computers.
const PairingPort = 49152

type Registry struct{ Dir string }

var (
	udidPattern  = regexp.MustCompile(`^[0-9A-Za-z-]{8,64}$`)
	aliasPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,39}$`)
)

func (r Registry) PairingPath(d Device) string {
	return filepath.Join(r.Dir, "pairing", d.UDID+".json")
}

func (r Registry) installedPath(d Device) string { return filepath.Join(r.Dir, "installed", d.UDID) }

// Installed returns the note about the app on the phone from last time, or "".
func (r Registry) Installed(d Device) string {
	raw, _ := os.ReadFile(r.installedPath(d))
	return strings.TrimSpace(string(raw))
}

// SaveInstalled remembers which app is on the phone.
func (r Registry) SaveInstalled(d Device, note string) error {
	return files.Write(r.installedPath(d), []byte(note+"\n"))
}

func (r Registry) List() ([]Device, error) {
	files, err := filepath.Glob(filepath.Join(r.Dir, "devices", "*.json"))
	if err != nil {
		return nil, err
	}
	bundleID := apple.BundleID(r.Dir)
	var external phone.SignedApp
	if path := os.Getenv("AIRSWIPE_EXTERNAL_IPA"); path != "" {
		external, err = phone.ReadSignedApp(path)
		if err != nil {
			return nil, fmt.Errorf("AIRSWIPE_EXTERNAL_IPA: %w", err)
		}
		if external.Pin <= 0 || external.Profile == "" || external.BundleID == "" {
			return nil, errors.New("AIRSWIPE_EXTERNAL_IPA needs a signed app with a bundle ID, AirswipePin and profile UUID")
		}
		bundleID = external.BundleID
	}
	devices := []Device{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		d := Device{Port: PairingPort, WDABundleID: bundleID, ExternalProfile: external.Profile, ExternalPin: external.Pin}
		if err := json.Unmarshal(raw, &d); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if !udidPattern.MatchString(d.UDID) || d.UDID+".json" != filepath.Base(f) {
			return nil, fmt.Errorf("%s: the udid is invalid or doesn't match the file name", f)
		}
		devices = append(devices, d)
	}
	return devices, nil
}

// Save adds or replaces a phone.
func (r Registry) Save(d Device) error {
	all, err := r.List()
	if err != nil {
		return err
	}
	if !udidPattern.MatchString(d.UDID) {
		return fault.New(fault.Usage, "that is not a UDID", "")
	}
	if d.Alias != "" && !aliasPattern.MatchString(d.Alias) {
		return fault.New(fault.Usage, fmt.Sprintf("%q can't be a name", d.Alias), "use letters, digits, - and _")
	}
	for _, other := range all {
		if d.Alias != "" && other.Alias == d.Alias && other.UDID != d.UDID {
			return fault.New(fault.Usage, fmt.Sprintf("another phone is already called %q", d.Alias), "choose another name")
		}
	}
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return err
	}
	return files.Write(filepath.Join(r.Dir, "devices", d.UDID+".json"), append(raw, '\n'))
}

// Remove deletes a phone and its pairing record from this computer.
func (r Registry) Remove(d Device) error {
	for _, f := range []string{r.PairingPath(d), r.installedPath(d), filepath.Join(r.Dir, "devices", d.UDID+".json")} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ValidUDID reports whether s looks like a UDID, and so is safe in a file name.
func ValidUDID(s string) bool { return udidPattern.MatchString(s) }

// Find returns the phone with this alias, UDID or unique start of a UDID.
func (r Registry) Find(name string) (Device, error) {
	all, err := r.List()
	if err != nil {
		return Device{}, err
	}
	var matches []Device
	for _, d := range all {
		if d.UDID == name || (d.Alias != "" && d.Alias == name) {
			return d, nil
		}
		if name != "" && strings.HasPrefix(d.UDID, name) {
			matches = append(matches, d)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0], nil
	case 0:
		return Device{}, fault.New(fault.Usage, fmt.Sprintf("no phone called %q", name), "run `airswipe status` to see all phones")
	}
	return Device{}, fault.New(fault.Usage, fmt.Sprintf("%q matches several phones", name), "use more of the UDID, or an alias")
}
