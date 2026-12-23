package workflow

import (
	"os"
	"path/filepath"
	"syscall"

	"github.com/muratcanozdemir/data_structures/capstone/disk"
	"github.com/muratcanozdemir/data_structures/capstone/record"
)

// holdCache marks the cache as in use until the returned function is called.
// Runs may share one. The first of them removes what a crash left behind, which
// it cannot do beside another: a file half written may be that one's.
func holdCache(dir string) (release func(), err error) {
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil {
		err = removeLeftovers(dir)
	}
	if err == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH)
	}
	if err != nil {
		lock.Close()
		return nil, err
	}
	return func() { lock.Close() }, nil
}

func removeLeftovers(dir string) error {
	if err := record.RemoveTemporaries(disk.OS, filepath.Join(dir, "journal")); err != nil {
		return err
	}
	for _, sub := range cacheDirs {
		err := record.RemoveTemporariesIn(disk.OS, filepath.Join(dir, sub), func(string) bool { return true })
		if err != nil {
			return err
		}
	}
	return nil
}
