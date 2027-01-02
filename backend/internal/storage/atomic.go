// Atomically publishes complete workspace files from private staging without exposing partial writes to readers.

package storage

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/maruel/mddb/backend/internal/utils"
)

// AtomicFilePrefix identifies incomplete workspace writes that usage scans
// and asset listings omit. A crash may leave such files behind; they are safe
// to delete.
const AtomicFilePrefix = ".mddb-write-"

// ErrFileTooLarge reports a stream longer than its staging limit.
var ErrFileTooLarge = errors.New("stream exceeds staging limit")

// WriteFile replaces path with a complete workspace file, preserving its permissions.
// New files use 0644. A failed write
// preserves the previous file and removes the same-directory temporary file.
func WriteFile(path string, data []byte) error {
	return writeFile(path, func(f *os.File) error { _, err := f.Write(data); return err })
}

// WriteFileReader atomically replaces path from an exact-size stream with bounded
// memory. A short, oversized, or failed stream preserves the prior publication
// and removes staging. Callers admit size before writing retained content.
func WriteFileReader(path string, data io.Reader, size int64) error {
	if size < 0 {
		return errors.New("negative file size")
	}
	return writeFile(path, func(f *os.File) error {
		// A full count does not prove successful input: the final bytes may
		// accompany a non-EOF source error, which must prevent publication.
		copied, err := io.Copy(f, io.LimitReader(data, size))
		if err != nil {
			return err
		}
		if copied != size {
			return io.ErrUnexpectedEOF
		}
		// Keep the probe's byte count and error independent too. An overlong
		// final byte can carry a source error that callers still need to see.
		extra, err := io.Copy(io.Discard, io.LimitReader(data, 1))
		if extra != 0 {
			return errors.Join(errors.New("stream exceeds declared file size"), err)
		}
		return err
	})
}

// StagedFile is complete private content awaiting publication on the
// filesystem it was staged on. Its name starts with [AtomicFilePrefix], so
// usage scans and asset listings exclude it.
type StagedFile struct {
	// Size is the exact staged byte count. Immutable.
	Size int64

	path string
}

// StageFile streams data of unknown length into private staging in directory
// dir with bounded memory, reading at most limit+1 bytes. A longer stream
// returns ErrFileTooLarge. Any failure removes staging; otherwise the caller
// owns the result and must Discard it unless Publish succeeds.
func StageFile(dir string, data io.Reader, limit int64) (*StagedFile, error) {
	if limit < 0 {
		return nil, errors.New("negative staging limit")
	}
	return stage(dir, func(f *os.File) error {
		copied, err := io.Copy(f, io.LimitReader(data, limit))
		if err != nil || copied < limit {
			return err
		}
		// An overlong byte and a source error are independent outcomes of
		// the probe.
		extra, err := io.Copy(io.Discard, io.LimitReader(data, 1))
		if extra != 0 {
			return errors.Join(ErrFileTooLarge, err)
		}
		return err
	})
}

// stage writes complete content to a private file in directory dir, removing
// it on failure.
func stage(dir string, write func(*os.File) error) (*StagedFile, error) {
	f, err := os.CreateTemp(dir, AtomicFilePrefix+"*")
	if err != nil {
		return nil, err
	}
	s := &StagedFile{path: f.Name()}
	err = write(f)
	if err == nil {
		var st os.FileInfo
		if st, err = f.Stat(); err == nil {
			s.Size = st.Size()
		}
	}
	if err == nil {
		err = f.Chmod(publishedMode)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return nil, errors.Join(err, s.Discard())
	}
	return s, nil
}

// Publish atomically replaces path, on the staging filesystem, with the staged
// content. It preserves an existing file's permissions; new files use 0644. A
// failure keeps the previous file and the staging.
func (s *StagedFile) Publish(path string) error {
	switch st, err := os.Stat(path); {
	case err == nil && st.Mode().Perm() != publishedMode:
		if err := os.Chmod(s.path, st.Mode().Perm()); err != nil {
			return err
		}
	case err != nil && !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := utils.ReplaceFile(s.path, path); err != nil {
		return err
	}
	s.path = ""
	return nil
}

// Discard removes unpublished staging. It does nothing after a successful Publish.
func (s *StagedFile) Discard() error {
	if s.path == "" {
		return nil
	}
	err := os.Remove(s.path)
	s.path = ""
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// publishedMode is the permission of a new published file.
const publishedMode fs.FileMode = 0o644

func writeFile(path string, write func(*os.File) error) error {
	s, err := stage(filepath.Dir(path), write)
	if err != nil {
		return err
	}
	return errors.Join(s.Publish(path), s.Discard())
}
