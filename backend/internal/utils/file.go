// Works on files and directories that another process or request is using.

package utils

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// RetryInUse runs a move, a removal or a listing. Windows refuses a move or a
// removal while anyone lists the directory, or reads a file in it, without
// sharing deletion, as [os.ReadDir] and [os.ReadFile] do. It also refuses to list
// a directory that is being removed. Such a use is short, so repeat the operation
// there for up to two seconds, as the go command does.
func RetryInUse(op func() error) error {
	const accessDenied, sharingViolation = syscall.Errno(5), syscall.Errno(32)
	// The waits add up to just under the next one, 2048 ms.
	for wait := time.Millisecond; ; wait *= 2 {
		err := op()
		if runtime.GOOS != "windows" || wait > 2*time.Second || (!errors.Is(err, accessDenied) && !errors.Is(err, sharingViolation)) {
			return err
		}
		time.Sleep(wait)
	}
}

// ReplaceFile atomically moves the staged file from over to, which is in the
// same directory or below it. A reader that holds the previous file keeps
// reading it.
//
// On Windows, [os.Rename] fails while anyone has the target open. A rename
// through a root replaces it when the readers share deletion, which Git and
// [os.OpenInRoot] do. It waits for other readers; see [RetryInUse].
func ReplaceFile(from, to string) (err error) {
	dir := filepath.Dir(from)
	target, err := filepath.Rel(dir, to)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	return RetryInUse(func() error { return root.Rename(filepath.Base(from), target) })
}
