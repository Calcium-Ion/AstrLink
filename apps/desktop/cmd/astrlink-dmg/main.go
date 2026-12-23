// Adapted from MyGo v0.9.0 cmd/mygo and the AstrLink DMG patch. See LICENSE.
package main

import (
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// finderHasCustomIcon is the Finder flag of folders with a custom icon.
const finderHasCustomIcon = 0x0400

// dmgBackgroundDir is the hidden folder of a disk image that holds the
// window's background picture.
const dmgBackgroundDir = ".background"

func main() {
	app := flag.String("app", "", "finalized AstrLink.app")
	output := flag.String("output", "", "destination disk image")
	bg := flag.String("background", "installer/macos-dmg-background.tiff", "Finder background")
	flag.Parse()
	if filepath.Base(*app) != "AstrLink.app" || *output == "" {
		log.Fatal("expected -app <AstrLink.app> -output <image.dmg>")
	}
	if err := buildDMG(*app, *output, *bg); err != nil {
		log.Fatal(err)
	}
}

func command(program string, args ...string) error {
	if output, err := exec.Command(program, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", program, err, output)
	}
	return nil
}

func buildDMG(app, output, bgFile string) error {
	dir := filepath.Dir(output)
	work, err := os.MkdirTemp(dir, ".dmg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	// The image starts as a copy of a folder holding all it shows, which
	// hdiutil sizes: on HFS+ and APFS every file takes whole blocks, more
	// than the sizes add up to. ditto keeps the bundle exactly as signed,
	// and copies it without cloning: hdiutil counts the blocks a file
	// takes, fewer than its size in a sparse file, which HFS+ cannot keep
	// sparse.
	src := filepath.Join(work, "src")
	appName := filepath.Base(app)
	if err := os.Mkdir(src, 0o755); err != nil {
		return err
	}
	if err := command("ditto", "--noclone", app, filepath.Join(src, appName)); err != nil {
		return err
	}
	if err := os.Symlink("/Applications", filepath.Join(src, "Applications")); err != nil {
		return err
	}
	// Finder hides the .app extension of bundles by default; hiding it with
	// the Finder flag, like create-dmg does, would make the signature fail
	// strict verification.

	if err := writeDSStore(filepath.Join(src, ".DS_Store"), appName, layout, nil); err != nil {
		return err
	}

	background := filepath.Join(dmgBackgroundDir, "background.tiff")
	if err := os.Mkdir(filepath.Join(src, dmgBackgroundDir), 0755); err != nil {
		return err
	}
	if err := command("ditto", bgFile, filepath.Join(src, background)); err != nil {
		return err
	}
	if err := command("ditto", filepath.Join(app, "Contents/Resources/AppIcon.icns"), filepath.Join(src, ".VolumeIcon.icns")); err != nil {
		return err
	}
	rw := filepath.Join(work, "rw.dmg")
	if err := createDMG("AstrLink", src, rw); err != nil {
		return err
	}

	mnt := filepath.Join(work, "mnt")
	if err := os.Mkdir(mnt, 0o755); err != nil {
		return err
	}
	disk, err := hdiutilAttach("-readwrite", "-noverify", "-noautoopen", "-nobrowse", "-mountpoint", mnt, rw)
	if err != nil {
		return err
	}
	attached := true
	defer func() {
		if attached {
			_ = exec.Command("hdiutil", "detach", "-force", disk).Run()
		}
	}()
	{
		if err := setFinderFlags(mnt, finderHasCustomIcon); err != nil {
			return err
		}
	}
	{
		bg, err := dmgFileOf(mnt, background)
		if err != nil {
			return fmt.Errorf("the disk image's background picture: %w", err)
		}
		if err := writeDSStore(filepath.Join(mnt, ".DS_Store"), appName, layout, bg); err != nil {
			return err
		}
	}
	// Created by macOS while the image is mounted.
	_ = os.RemoveAll(filepath.Join(mnt, ".fseventsd"))
	_ = os.RemoveAll(filepath.Join(mnt, ".Trashes"))
	if err := hdiutilRetrying("detach", disk); err != nil {
		return err
	}
	attached = false

	return convertDMG(rw, output)
}

// convertDMG writes rw as a compressed read-only image. macOS 27 fails
// "hdiutil convert" with "Resource temporarily unavailable", and asks for
// "diskutil image create from" instead, which overwrites dmg as -ov does;
// older systems, whose diskutil has no image verb, use hdiutil.
func convertDMG(rw, dmg string) error {
	if exec.Command("diskutil", "image", "create", "from", "-h").Run() == nil {
		return command("diskutil", "image", "create", "from", "--format", "ULMO", rw, dmg)
	}
	return command("hdiutil", "convert", rw, "-format", "ULMO", "-ov", "-o", dmg)
}

// dmgFilesystems are the filesystems createDMG tries, in order. Tests
// leave out HFS+ to build an image on APFS.
var dmgFilesystems = []string{"HFS+", "APFS"}

// createDMG creates a writable image of src, on HFS+, or on APFS when
// HFS+ fails for another reason than a busy resource: on macOS 26.7.1,
// "hdiutil create -srcfolder" fails on HFS+ with "no mountable file
// systems" or "Device not configured", and works on APFS (#1352). APFS
// needs macOS 10.13, and the ULMO image buildDMG converts it to 10.15
// already. An error says how each filesystem failed.
func createDMG(volume, src, out string) error {
	var errs []error
	for _, fs := range dmgFilesystems {
		err := hdiutilRetrying(hdiutilCreateArgs(fs, volume, src, out)...)
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("on %s: %w", fs, err))
		// Still busy after hdiutilRetrying's retries, which wrap the last
		// attempt's error: another filesystem would wait for the same.
		last := err
		if u := errors.Unwrap(err); u != nil {
			last = u
		}
		if hdiutilBusy(last) {
			break
		}
	}
	return errors.Join(errs...)
}

// hdiutilCreateArgs creates a writable image of src on the filesystem fs,
// HFS+ or APFS, as large as its contents need. hdiutil runs without
// -quiet, which would leave out of the error why it failed.
func hdiutilCreateArgs(fs, volume, src, out string) []string {
	args := []string{"create", "-ov", "-volname", volume, "-srcfolder", src, "-fs", fs}
	if fs == "HFS+" {
		args = append(args, "-fsargs", "-c c=64,a=16,e=16")
	}
	return append(args, "-format", "UDRW", out)
}

// hdiutilAttach attaches a disk image and returns the device of its whole
// disk, as /dev/disk4, which hdiutil prints first. Detaching that device,
// as create-dmg does, works even after an earlier attempt unmounted the
// volume but could not eject the disk, when its mount point is gone.
func hdiutilAttach(args ...string) (string, error) {
	cmd := exec.Command("hdiutil", append([]string{"attach"}, args...)...)
	var errOut strings.Builder
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("hdiutil attach %s: %v\n%s", strings.Join(args, " "), err, strings.TrimSpace(errOut.String()))
	}
	disk, err := attachedDisk(string(out))
	if err != nil {
		return "", fmt.Errorf("hdiutil attach %s: %v\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return disk, nil
}

// attachedDisk returns the first device that "hdiutil attach" prints.
func attachedDisk(out string) (string, error) {
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && strings.HasPrefix(f[0], "/dev/disk") {
			return f[0], nil
		}
	}
	return "", errors.New("no device attached")
}

// hdiutilRetrying runs hdiutil, again while it fails with "Resource busy",
// which hdiutil reports when a service such as Spotlight or an antivirus
// holds an image, a file it reads or a volume it detaches: it waits 2, 4, 8
// then 16 seconds before trying again, as create-dmg does. An error after
// retries also says how the first attempt failed.
func hdiutilRetrying(args ...string) error {
	var first, err error
	for i := range 5 {
		if err = command("hdiutil", args...); err == nil {
			return nil
		}
		if first == nil {
			first = err
		}
		if !hdiutilBusy(err) {
			break
		}
		if i < 4 {
			time.Sleep(time.Duration(2<<i) * time.Second)
		}
	}
	if err != first {
		return fmt.Errorf("%w\nfirst attempt: %v", err, first)
	}
	return err
}

// hdiutilBusy reports whether hdiutil failed because a resource was busy.
func hdiutilBusy(err error) bool {
	return strings.Contains(err.Error(), "Resource busy")
}

// setFinderFlags sets the Finder flags of a file or folder, which are
// stored at offset 8 of its com.apple.FinderInfo attribute.
func setFinderFlags(path string, flags uint16) error {
	var info [32]byte
	info[8], info[9] = byte(flags>>8), byte(flags)
	return command("/usr/bin/xattr", "-wx", "com.apple.FinderInfo", hex.EncodeToString(info[:]), path)
}
