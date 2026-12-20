//go:build windows && amd64

package wincloud

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const hndIconRegistryBase = `SOFTWARE\Classes\Applications\Explorer.exe\Drives`

// HND uses original provider-identification artwork, not a third-party
// executable icon. Separate colors/shapes distinguish Google, future Dropbox
// and the current generated writable test scope.
func providerIconColor(provider string) (color.NRGBA, error) {
	switch provider {
	case "google", "google-full", "onedrive-full":
		return color.NRGBA{0x18, 0x7c, 0xe8, 0xff}, nil
	case "dropbox":
		return color.NRGBA{0x06, 0x61, 0xf9, 0xff}, nil
	case "test":
		return color.NRGBA{0x21, 0x74, 0x64, 0xff}, nil
	default:
		return color.NRGBA{}, errors.New("unsupported cloud provider icon")
	}
}
func roundedRect(x, y, w, h, pad int) bool {
	if x < pad || x >= w-pad || y < pad || y >= h-pad {
		return false
	}
	r := w / 7
	px := x - pad
	py := y - pad
	ww := w - 2*pad
	hh := h - 2*pad
	if px >= r && px < ww-r {
		return true
	}
	if py >= r && py < hh-r {
		return true
	}
	cx := r
	cy := r
	if px >= ww-r {
		cx = ww - r - 1
	}
	if py >= hh-r {
		cy = hh - r - 1
	}
	dx := px - cx
	dy := py - cy
	return dx*dx+dy*dy <= r*r
}
func insidePoly(x, y float64, points [][2]float64) bool {
	inside := false
	j := len(points) - 1
	for i := 0; i < len(points); i++ {
		xi, yi := points[i][0], points[i][1]
		xj, yj := points[j][0], points[j][1]
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			inside = !inside
		}
		j = i
	}
	return inside
}
func paintPolygon(img *image.NRGBA, corners [][2]float64, c color.NRGBA) {
	b := img.Bounds()
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			nx := (float64(x) + .5) / float64(b.Dx())
			ny := (float64(y) + .5) / float64(b.Dy())
			if insidePoly(nx, ny, corners) {
				img.SetNRGBA(x, y, c)
			}
		}
	}
}
func renderProviderBadge(provider string, sz int) (*image.NRGBA, error) {
	mainColor, e := providerIconColor(provider)
	if e != nil {
		return nil, e
	}
	if sz < 16 || sz > 256 {
		return nil, errors.New("invalid cloud badge size")
	}
	img := image.NewNRGBA(image.Rect(0, 0, sz, sz))
	if provider == "google-full" || provider == "onedrive-full" {
		fullDisk(img, provider == "onedrive-full")
		return img, nil
	}
	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			if roundedRect(x, y, sz, sz, 1) {
				img.SetNRGBA(x, y, color.NRGBA{0xfd, 0xfe, 0xff, 0xff})
			}
		}
	}
	if provider == "google" {
		// An original three-band triangle: provider-specific recognition,
		// clean edges at 16/32px and no copied trademark asset.
		paintPolygon(img, [][2]float64{{.47, .16}, {.60, .16}, {.36, .72}, {.21, .72}}, color.NRGBA{0x24, 0xa1, 0x4e, 0xff})
		paintPolygon(img, [][2]float64{{.60, .16}, {.83, .69}, {.70, .82}, {.47, .29}}, color.NRGBA{0xfa, 0xb9, 0x23, 0xff})
		paintPolygon(img, [][2]float64{{.21, .72}, {.34, .52}, {.76, .52}, {.86, .73}, {.74, .83}, {.27, .83}}, mainColor)
	} else if provider == "dropbox" {
		// Distinct blue diamond tile reserved for a real future connector.
		for _, cx := range []float64{.32, .68} {
			for _, cy := range []float64{.34, .58} {
				paintPolygon(img, [][2]float64{{cx, cy - .14}, {cx + .15, cy}, {cx, cy + .14}, {cx - .15, cy}}, mainColor)
			}
		}
	} else {
		paintPolygon(img, [][2]float64{{.18, .25}, {.82, .25}, {.82, .72}, {.18, .72}}, mainColor)
		paintPolygon(img, [][2]float64{{.24, .29}, {.76, .29}, {.76, .65}, {.24, .65}}, color.NRGBA{0xff, 0xff, 0xff, 0xff})
		paintPolygon(img, [][2]float64{{.34, .79}, {.66, .79}, {.66, .87}, {.34, .87}}, mainColor)
	}
	return img, nil
}
func makeProviderIcon(provider string) ([]byte, error) {
	sizes := []int{16, 32, 48, 64, 128, 256}
	chunks := make([][]byte, len(sizes))
	for i, sz := range sizes {
		img, e := renderProviderBadge(provider, sz)
		if e != nil {
			return nil, e
		}
		var b bytes.Buffer
		if e = png.Encode(&b, img); e != nil {
			return nil, e
		}
		chunks[i] = b.Bytes()
	}
	var ico bytes.Buffer
	_ = binary.Write(&ico, binary.LittleEndian, uint16(0))
	_ = binary.Write(&ico, binary.LittleEndian, uint16(1))
	_ = binary.Write(&ico, binary.LittleEndian, uint16(len(sizes)))
	offset := uint32(6 + len(sizes)*16)
	for i, sz := range sizes {
		n := uint8(sz)
		_, _ = ico.Write([]byte{n, n, 0, 0})
		_ = binary.Write(&ico, binary.LittleEndian, uint16(1))
		_ = binary.Write(&ico, binary.LittleEndian, uint16(32))
		_ = binary.Write(&ico, binary.LittleEndian, uint32(len(chunks[i])))
		_ = binary.Write(&ico, binary.LittleEndian, offset)
		offset += uint32(len(chunks[i]))
	}
	for _, blob := range chunks {
		_, _ = ico.Write(blob)
	}
	return ico.Bytes(), nil
}
func providerIconFile(provider string) (string, error) {
	base, e := AppStateDir()
	if e != nil {
		return "", e
	}
	path := filepath.Join(filepath.Dir(base), "DriveIcons")
	if e = os.MkdirAll(path, 0700); e != nil {
		return "", e
	}
	if e = privateDir(path); e != nil {
		return "", e
	}
	target := filepath.Join(path, provider+".ico")
	content, e := makeProviderIcon(provider)
	if e != nil {
		return "", e
	}
	if info, e := os.Lstat(target); e == nil {
		if !info.Mode().IsRegular() || info.Size() > 2<<20 {
			return "", errors.New("untrusted provider icon file")
		}
		previous, e := os.ReadFile(target)
		if e != nil {
			return "", e
		}
		if bytes.Equal(previous, content) {
			return target, nil
		}
		return "", errors.New("existing provider icon cannot be overwritten")
	} else if !errors.Is(e, os.ErrNotExist) {
		return "", e
	}
	f, e := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	_, e = f.Write(content)
	if e == nil {
		e = f.Sync()
	}
	e2 := f.Close()
	if e != nil {
		return "", e
	}
	if e2 != nil {
		return "", e2
	}
	return target, nil
}

// Provider branding is installed per-user, not in HKLM and never by modifying
// a Google/Dropbox client's own registry keys. Refuse to claim an existing
// drive letter whose icon is owned by another application.
func applyDriveIcon(letter, provider, label, root string) error {
	if len(letter) != 2 || letter[1] != ':' || !strings.ContainsRune(cloudLetterOrder, rune(letter[0])) {
		return errors.New("unrecognized HND CloudDrive letter")
	}
	target, exists, e := currentDosTarget(letter[0])
	if e != nil {
		return e
	}
	if !exists || !isOwnSubstMapping(target, root) {
		return errors.New("drive icon target does not match HND owner")
	}
	if len(label) > 90 || strings.ContainsAny(label, "\r\n\x00") {
		return errors.New("unsafe provider label")
	}
	path, e := providerIconFile(provider)
	if e != nil {
		return e
	}
	keyName := hndIconRegistryBase + `\` + string(letter[0])
	key, e := registry.OpenKey(registry.CURRENT_USER, keyName, registry.QUERY_VALUE)
	if e == nil {
		owner, _, ownerErr := key.GetStringValue("HNDDriveOwner")
		key.Close()
		if ownerErr != nil || owner != "HNDCloudDrive:"+root {
			return errors.New("drive has custom icon settings owned by another program")
		}
	} else if !errors.Is(e, registry.ErrNotExist) {
		return e
	}
	key, _, e = registry.CreateKey(registry.CURRENT_USER, keyName, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return e
	}
	if e = key.SetStringValue("HNDDriveOwner", "HNDCloudDrive:"+root); e != nil {
		key.Close()
		return e
	}
	key.Close()
	for _, entry := range []struct{ sub, value string }{
		{"DefaultIcon", fmt.Sprintf("%s,0", path)},
		{"DefaultLabel", label},
	} {
		k, _, openErr := registry.CreateKey(registry.CURRENT_USER, keyName+`\`+entry.sub, registry.SET_VALUE)
		if openErr != nil {
			return openErr
		}
		writeErr := k.SetStringValue("", entry.value)
		closeErr := k.Close()
		if writeErr != nil {
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
