// Command winres writes the Windows resource object (.syso) that
// scripts/build_desktop_windows links into RubyMUD.exe: the app icon (made
// from build/appicon.png, the same picture as the macOS icon), the version
// information Explorer shows under Properties → Details, and the application
// manifest (per-monitor DPI awareness, common controls v6, no elevation).
//
// The icon group gets resource ID 3: Wails loads that ID for the window and
// taskbar icon. Run from go/cmd/rubymud-desktop; `go build` links every
// rsrc_windows_<arch>.syso in the package directory into a windows/<arch>
// build, without cgo:
//
//	go run ./build/winres -version v0.4.0 -arch amd64 -out rsrc_windows_amd64.syso
package main

import (
	"flag"
	"fmt"
	"image"
	_ "image/png"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
)

// appIconID is the icon group Wails' Windows window code loads
// (NewIconFromResource(…, 3)); Explorer shows the first group, also this one.
const appIconID = winres.ID(3)

func main() {
	ver := flag.String("version", "dev", "version string (git describe), e.g. v0.4.0 or v0.4.0-3-gabc1234")
	arch := flag.String("arch", "amd64", "target architecture: amd64 or arm64")
	icon := flag.String("icon", "build/appicon.png", "square PNG the icon is made from")
	out := flag.String("out", "", "output file (default rsrc_windows_<arch>.syso)")
	flag.Parse()

	if err := run(*ver, *arch, *icon, *out); err != nil {
		log.Fatalf("winres: %v", err)
	}
}

func run(ver, arch, iconPath, out string) error {
	targets := map[string]winres.Arch{"amd64": winres.ArchAMD64, "arm64": winres.ArchARM64}
	target, ok := targets[arch]
	if !ok {
		return fmt.Errorf("unsupported arch %q", arch)
	}
	if out == "" {
		out = "rsrc_windows_" + arch + ".syso"
	}

	f, err := os.Open(iconPath)
	if err != nil {
		return err
	}
	img, _, err := image.Decode(f)
	_ = f.Close()
	if err != nil {
		return fmt.Errorf("decode %s: %w", iconPath, err)
	}
	ico, err := winres.NewIconFromResizedImage(img, []int{256, 64, 48, 32, 24, 16})
	if err != nil {
		return err
	}

	rs := winres.ResourceSet{}
	if err := rs.SetIcon(appIconID, ico); err != nil {
		return err
	}

	numeric := numericVersion(ver)
	vi := version.Info{FileVersion: numeric, ProductVersion: numeric}
	for key, value := range map[string]string{
		version.ProductName:      "RubyMUD",
		version.FileDescription:  "RubyMUD",
		version.CompanyName:      "RubyMUD",
		version.InternalName:     "RubyMUD",
		version.OriginalFilename: "RubyMUD.exe",
		version.LegalCopyright:   "Apache License 2.0",
		version.ProductVersion:   ver,
		version.FileVersion:      ver,
	} {
		if err := vi.Set(version.LangDefault, key, value); err != nil {
			return err
		}
	}
	rs.SetVersionInfo(vi)

	rs.SetManifest(winres.AppManifest{
		Identity:            winres.AssemblyIdentity{Name: "com.rubymud.desktop", Version: numeric},
		Description:         "RubyMUD",
		Compatibility:       winres.Win10AndAbove,
		ExecutionLevel:      winres.AsInvoker,
		DPIAwareness:        winres.DPIPerMonitorV2,
		UseCommonControlsV6: true,
	})

	w, err := os.Create(out)
	if err != nil {
		return err
	}
	if err := rs.WriteObject(w, target); err != nil {
		_ = w.Close()
		return err
	}
	return w.Close()
}

// releaseVersion matches a release tag (v0.4.0, v0.4.0.1), optionally followed
// by git describe's "-<commits>-g<sha>" and "-dirty".
var releaseVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?(?:\.(\d+))?(-.*)?$`)

// numericVersion turns a git-describe version into the four numbers Windows
// keeps: v0.4.0 -> 0.4.0.0, v0.4.0.1 -> 0.4.0.1, v0.4.0-3-gabc1234 -> 0.4.0.3
// (commits since the tag), anything else (dev-abc1234) -> 0.0.0.0.
func numericVersion(v string) [4]uint16 {
	var n [4]uint16
	m := releaseVersion.FindStringSubmatch(v)
	if m == nil {
		return n
	}
	for i := 1; i <= 4; i++ {
		if x, err := strconv.ParseUint(m[i], 10, 16); err == nil {
			n[i-1] = uint16(x)
		}
	}
	if m[4] == "" && m[5] != "" {
		// "-3-gabc1234[-dirty]": the count of commits since the tag.
		if parts := strings.Split(m[5], "-"); len(parts) >= 3 && strings.HasPrefix(parts[2], "g") {
			if x, err := strconv.ParseUint(parts[1], 10, 16); err == nil {
				n[3] = uint16(x)
			}
		}
	}
	return n
}
