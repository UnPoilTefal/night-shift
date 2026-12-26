package confine

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// abi rend la version de Landlock du noyau.
func abi() (int, error) {
	v, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 || int(v) < 1 { // #nosec G115 -- un petit numéro de version
		return 0, ErrUnavailable
	}
	return int(v), nil // #nosec G115 -- idem
}

// Check dit si le système sait confiner un programme.
func Check() error {
	_, err := abi()
	return err
}

// Exec remplace le processus courant par argv, confiné : partout ailleurs que
// sous dir, il garde les droits de son utilisateur. Il ne rend la main qu'en
// cas d'échec, et le programme n'est alors pas lancé.
func Exec(dir string, argv []string) error {
	version, err := abi()
	if err != nil {
		return err
	}
	return execWith(version, dir, argv)
}

// execWith limite Landlock à la version donnée ; les tests imitent ainsi les
// noyaux plus anciens.
func execWith(version int, dir string, argv []string) error {
	if len(argv) == 0 {
		return errors.New("aucun programme à lancer")
	}
	bin, err := exec.LookPath(argv[0])
	if err != nil {
		return fmt.Errorf("programme introuvable : %s", argv[0])
	}
	// Landlock s'applique au fil courant, et execve ne garde que lui.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := restrict(version, dir); err != nil {
		return err
	}
	return syscall.Exec(bin, argv, os.Environ()) // #nosec G204 G702 -- programme configuré par l'opérateur
}

// restrict retire au fil courant, et à ce qu'il lancera, l'écriture sous dir.
// Landlock ferme aussi, à lui seul, /proc/<pid>/fd et /proc/<pid>/mem des
// processus qui ne sont pas confinés avec lui.
func restrict(version int, dir string) error {
	file := uint64(unix.LANDLOCK_ACCESS_FS_WRITE_FILE)
	folder := uint64(unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM)
	if version >= 2 {
		folder |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if version >= 3 {
		file |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	attr := unix.LandlockRulesetAttr{Handled_access_fs: file | folder}
	if version >= 6 {
		// Aucun signal hors de ce qui est confiné.
		attr.Scoped = unix.LANDLOCK_SCOPE_SIGNAL
	}
	r, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0) // #nosec G103 -- appel système sans enveloppe
	if errno != 0 {
		return fmt.Errorf("règles de Landlock : %w", errno)
	}
	rules := int(r) // #nosec G115 -- un descripteur
	defer func() { _ = unix.Close(rules) }()

	open, err := siblings(dir)
	if err != nil {
		return err
	}
	for _, path := range open {
		if err := allow(rules, path, file, folder); err != nil {
			return err
		}
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no_new_privs : %w", err)
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(rules), 0, 0); errno != 0 {
		return fmt.Errorf("application de Landlock : %w", errno)
	}
	return nil
}

// siblings rend tout ce qui n'est ni dir, ni l'un de ses parents : les entrées
// de chaque parent, sauf celle qui mène à dir. Landlock n'a que des
// permissions, sans exception possible sous un dossier permis.
func siblings(dir string) ([]string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	kept, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, errors.New("dossier à protéger introuvable")
	}
	var out []string
	for ; kept != "/"; kept = filepath.Dir(kept) {
		parent := filepath.Dir(kept)
		entries, err := os.ReadDir(parent)
		if err != nil {
			return nil, errors.New("un parent du dossier à protéger est illisible")
		}
		for _, e := range entries {
			// La cible d'un lien a sa propre entrée, ou n'est pas permise.
			if path := filepath.Join(parent, e.Name()); path != kept && e.Type()&os.ModeSymlink == 0 {
				out = append(out, path)
			}
		}
	}
	return out, nil
}

// allow permet l'écriture sur path et dessous. Un chemin qui ne s'ouvre pas
// reste interdit.
func allow(rules int, path string, file, folder uint64) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil
	}
	rule := unix.LandlockPathBeneathAttr{Allowed_access: file, Parent_fd: int32(fd)} // #nosec G115 -- un descripteur
	if st.Mode&unix.S_IFMT == unix.S_IFDIR {
		rule.Allowed_access |= folder
	}
	_, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(rules), unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule)), 0, 0, 0) // #nosec G103 -- appel système sans enveloppe
	if errno != 0 {
		return fmt.Errorf("règle de Landlock : %w", errno)
	}
	return nil
}
