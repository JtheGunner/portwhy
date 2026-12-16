package devserver

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
)

// maxFileSize bounds how much of a Git metadata file is read.
const maxFileSize = 4096

var (
	errNotRegular = errors.New("not a regular file")
	errTooLarge   = errors.New("file too large")
)

// FileSystem is what the detector reads from. Paths are absolute.
type FileSystem interface {
	Stat(path string) (fs.FileInfo, error)
	// ReadFile returns the content of a small regular file.
	ReadFile(path string) ([]byte, error)
}

// OSFileSystem reads the real file system. The paths come from directories
// that other users may control, so ReadFile refuses symlinks, pipes, devices
// and large files.
type OSFileSystem struct{}

// Stat implements FileSystem.
func (OSFileSystem) Stat(path string) (fs.FileInfo, error) {
	return os.Stat(path)
}

// ReadFile implements FileSystem.
func (OSFileSystem) ReadFile(path string) (content []byte, err error) {
	// Checks happen on the opened file, so the path cannot be swapped in
	// between: symlinks fail to open, a pipe does not block and a terminal
	// does not become the controlling one.
	const flags = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW | syscall.O_NOCTTY
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", path, errNotRegular)
	}
	content, err = io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxFileSize {
		return nil, fmt.Errorf("%s: %w", path, errTooLarge)
	}
	return content, nil
}
