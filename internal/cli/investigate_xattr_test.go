package cli

import (
	"bytes"
	"encoding/binary"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/UnPoilTefal/night-shift/internal/investigation"
)

const (
	accessACL  = "system.posix_acl_access"
	defaultACL = "system.posix_acl_default"
)

// acl rend une ACL POSIX qui refuse tout à l'utilisateur 1000 :
// u::rwx, u:1000:---, g::r-x, m::r-x, o::r-x.
func acl() []byte {
	b := binary.LittleEndian.AppendUint32(nil, 2)
	for _, e := range []struct {
		tag, perm uint16
		id        uint32
	}{{1, 7, 0xffffffff}, {2, 0, 1000}, {4, 5, 0xffffffff}, {0x10, 5, 0xffffffff}, {0x20, 5, 0xffffffff}} {
		b = binary.LittleEndian.AppendUint16(b, e.tag)
		b = binary.LittleEndian.AppendUint16(b, e.perm)
		b = binary.LittleEndian.AppendUint32(b, e.id)
	}
	return b
}

// set pose l'attribut, ou saute l'essai là où il n'existe pas.
func set(t *testing.T, path, name string, value []byte) {
	t.Helper()
	if err := unix.Setxattr(path, name, value, 0); errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.EPERM) {
		t.Skipf("%s n'est pas géré ici : %v", name, err)
	} else if err != nil {
		t.Fatal(err)
	}
}

func has(path, name string) bool {
	n, err := unix.Getxattr(path, name, make([]byte, 4096))
	return err == nil && n > 0
}

func TestACLsOfTheResultDirectoryAreRemoved(t *testing.T) {
	dir := t.TempDir()
	set(t, dir, accessACL, acl())
	set(t, dir, defaultACL, acl())
	var stderr bytes.Buffer
	if err := settle(dir, investigation.Result{Request: "x", State: investigation.Done}, &stderr); err != nil || stderr.Len() > 0 {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	for _, name := range []string{accessACL, defaultACL} {
		for _, path := range []string{dir, filepath.Join(dir, investigation.ResultFile)} {
			if has(path, name) {
				t.Errorf("%s reste sur %s", name, filepath.Base(path))
			}
		}
	}
}

func TestExtendedAttributesAreRemovedOrReported(t *testing.T) {
	const name = "user.nom-choisi-par-l-agent"
	dir := t.TempDir()
	set(t, dir, name, []byte("x"))
	prev := removeXattr
	t.Cleanup(func() { removeXattr = prev })

	// Un échec se dit, sans le nom, et n'empêche pas d'écrire le résultat.
	removeXattr = func(string, string) error { return unix.EACCES }
	var stderr bytes.Buffer
	if err := settle(dir, investigation.Result{Request: "x", State: investigation.Done}, &stderr); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "ACL du dossier du résultat non retirés : 1, permission denied") || strings.Contains(stderr.String(), "nom-choisi") {
		t.Errorf("stderr : %s", &stderr)
	}
	if _, err := investigation.ReadResult(filepath.Join(dir, investigation.ResultFile), "x"); err != nil {
		t.Error(err)
	}

	removeXattr = prev
	stderr.Reset()
	if err := settle(dir, investigation.Result{Request: "x", State: investigation.Done}, &stderr); err != nil || stderr.Len() > 0 || has(dir, name) {
		t.Errorf("%v, attribut présent : %v\n%s", err, has(dir, name), &stderr)
	}
}
