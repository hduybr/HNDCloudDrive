//go:build windows && amd64

package wincloud

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"image"
	"image/color"
	"unsafe"
)

// Draw the badge and the disk together so the provider remains recognizable
// in both small-icon and tile views.
func fullDisk(img *image.NRGBA, microsoft bool) {
	fill := func(c uint32, p ...[2]float64) {
		paintPolygon(img, p, color.NRGBA{byte(c >> 16), byte(c >> 8), byte(c), 255})
	}
	fill(0x475468, [2]float64{.04, .65}, [2]float64{.96, .65}, [2]float64{.96, .88}, [2]float64{.04, .88})
	fill(0xc7d1db, [2]float64{.04, .65}, [2]float64{.25, .38}, [2]float64{.75, .38}, [2]float64{.96, .65})
	fill(0x65eeb5, [2]float64{.77, .73}, [2]float64{.88, .73}, [2]float64{.88, .8}, [2]float64{.77, .8})
	if microsoft {
		// Blue cloud badge on the same silver disk, with a lighter foreground.
		b := img.Bounds()
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				u, v := (float64(x)+.5)/float64(b.Dx()), (float64(y)+.5)/float64(b.Dy())
				circle := func(cx, cy, r float64) bool { dx, dy := u-cx, v-cy; return dx*dx+dy*dy < r*r }
				if circle(.53, .28, .236) || circle(.31, .334, .175) || circle(.72, .41, .158) || circle(.216, .44, .13) || (u > .21 && u < .72 && v >= .3 && v < .567) {
					c := color.NRGBA{0x06, 0x56, 0xc1, 255}
					if v > .54-.33*u {
						c = color.NRGBA{0x0a, 0x92, 0xe2, 255}
					}
					if v > .29+.35*u {
						c = color.NRGBA{0x38, 0xba, 0xf1, 255}
					}
					img.SetNRGBA(x, y, c)
				}
			}
		}
		return
	}
	fill(0xffffff, [2]float64{.09, .45}, [2]float64{.33, .04}, [2]float64{.56, .04}, [2]float64{.8, .45}, [2]float64{.68, .65}, [2]float64{.21, .65})
	fill(0x169c57, [2]float64{.13, .45}, [2]float64{.35, .075}, [2]float64{.54, .075}, [2]float64{.225, .61})
	fill(0xffba12, [2]float64{.35, .075}, [2]float64{.54, .075}, [2]float64{.76, .45}, [2]float64{.665, .61})
	fill(0x3479ed, [2]float64{.13, .45}, [2]float64{.76, .45}, [2]float64{.665, .61}, [2]float64{.225, .61})
}

func refreshDisk(letter string) {
	p, _ := windows.UTF16PtrFromString(letter + ":\\")
	hndNotifyAssociations.Call(0x2000, 5, uintptr(unsafe.Pointer(p)), 0) // SHCNE_UPDATEITEM, SHCNF_PATHW
}

// FullDiskIcon runs only after the private rclone endpoint reports ready.
// Leave any pre-existing customizations alone and never store email in HKCU.
func FullDiskIcon(letter string, microsoft, dropbox bool) func() {
	noop := func() {}
	if len(letter) != 1 || letter[0] < 'E' || letter[0] > 'Z' {
		return noop
	}
	if _, exists, e := currentDosTarget(letter[0]); e != nil || !exists {
		return noop
	}
	id := "google-full"
	if microsoft {
		id = "onedrive-full"
	}
	if dropbox {
		id = "dropbox"
	}
	path, e := providerIconFile(id)
	if e != nil {
		return noop
	}
	parent := hndIconRegistryBase + "\\" + letter
	name := parent + "\\DefaultIcon"
	k, existing, e := registry.CreateKey(registry.CURRENT_USER, name, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return noop
	}
	value := path + ",0"
	if existing {
		v, _, err := k.GetStringValue("")
		if err != nil || v != value {
			k.Close()
			return noop
		}
	}
	if !existing {
		e = k.SetStringValue("", value)
	}
	k.Close()
	if e != nil {
		return noop
	}
	refreshDisk(letter)
	return func() {
		k, e := registry.OpenKey(registry.CURRENT_USER, name, registry.QUERY_VALUE|registry.SET_VALUE)
		if e != nil {
			return
		}
		defer k.Close()
		v, _, e := k.GetStringValue("")
		if e != nil || v != value || k.DeleteValue("") != nil {
			return
		}
		if info, e := k.Stat(); e == nil && info.ValueCount == 0 && info.SubKeyCount == 0 {
			_ = registry.DeleteKey(registry.CURRENT_USER, name)
		}
		refreshDisk(letter)
	}
}
