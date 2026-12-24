package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// getattrlist attribute bits (sys/attr.h).
const (
	attrBitMapCount = 5
	attrCmnCrtime   = 0x00000200
	attrCmnFileID   = 0x02000000
	attrVolInfo     = 0x80000000
	attrVolSize     = 0x00000004
	attrVolName     = 0x00002000
	attrVolUUID     = 0x00040000
)

// getAttrs calls getattrlist(2) for path with the common attributes cmn
// and the volume attributes vol, and returns the attributes after the
// buffer's length.
func getAttrs(path string, cmn, vol uint32) ([]byte, error) {
	// struct attrlist: bitmapcount and reserved, then common, volume,
	// directory, file and fork attributes.
	list := [6]uint32{attrBitMapCount, cmn, vol, 0, 0, 0}
	buf := make([]byte, 1024)
	p, err := syscall.BytePtrFromString(path)
	if err != nil {
		return nil, err
	}
	if _, _, e := syscall.Syscall6(syscall.SYS_GETATTRLIST,
		uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&list)),
		uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), 0, 0); e != 0 {
		return nil, &os.PathError{Op: "getattrlist", Path: path, Err: e}
	}
	n := binary.LittleEndian.Uint32(buf)
	if n < 4 || int(n) > len(buf) {
		return nil, fmt.Errorf("getattrlist %s: bad length %d", path, n)
	}
	return buf[4:n], nil
}

// timespec reads a struct timespec.
func timespec(b []byte) time.Time {
	return time.Unix(int64(binary.LittleEndian.Uint64(b)), int64(binary.LittleEndian.Uint64(b[8:]))).UTC()
}

// fileID returns the catalog node ID of path.
func fileID(path string) (uint32, error) {
	b, err := getAttrs(path, attrCmnFileID, 0)
	if err != nil {
		return 0, err
	}
	return uint32(binary.LittleEndian.Uint64(b)), nil
}

// dmgFileOf reads what the alias and bookmark of the file at rel, a path
// in the volume mounted at mnt, hold.
func dmgFileOf(mnt, rel string) (*dmgFile, error) {
	// The volume: its creation date, size, name and UUID, in that order
	// (common attributes first, then volume attributes by bit).
	b, err := getAttrs(mnt, attrCmnCrtime, attrVolInfo|attrVolSize|attrVolName|attrVolUUID)
	if err != nil {
		return nil, err
	}
	if len(b) < 16+8+8+16 {
		return nil, errors.New("getattrlist: short volume attributes")
	}
	f := &dmgFile{volumeCreated: timespec(b)}
	f.volumeSize = binary.LittleEndian.Uint64(b[16:])
	ref := b[24:]
	off, size := int32(binary.LittleEndian.Uint32(ref)), binary.LittleEndian.Uint32(ref[4:])
	if off < 0 || int(off)+int(size) > len(ref) || size == 0 {
		return nil, errors.New("getattrlist: bad volume name")
	}
	f.volume = string(ref[off : off+int32(size)-1])
	u := b[32 : 32+16]
	f.volumeUUID = fmt.Sprintf("%X-%X-%X-%X-%X", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
	// Where the system says the volume is mounted: /private/tmp/x for
	// /tmp/x.
	var st syscall.Statfs_t
	if err := syscall.Statfs(mnt, &st); err != nil {
		return nil, &os.PathError{Op: "statfs", Path: mnt, Err: err}
	}
	on := make([]byte, 0, len(st.Mntonname))
	for _, c := range st.Mntonname {
		if c == 0 {
			break
		}
		on = append(on, byte(c))
	}
	f.mount = string(on)

	path := mnt
	for _, name := range strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/") {
		path = filepath.Join(path, name)
		id, err := fileID(path)
		if err != nil {
			return nil, err
		}
		f.path = append(f.path, name)
		f.ids = append(f.ids, id)
	}
	b, err = getAttrs(path, attrCmnCrtime, 0)
	if err != nil {
		return nil, err
	}
	f.created = timespec(b)
	return f, f.check()
}
