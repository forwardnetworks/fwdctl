// Package osfiles reads files from the operating system for the NQE checker (nqeport.Files).
package osfiles

import (
	"io"
	"io/fs"
	"os"

	"github.com/forwardnetworks/fwdctl/nqeport"
)

type files struct{}

// New returns the operating system's files.
func New() nqeport.Files { return files{} }

func (files) IsFile(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func (files) ReadFile(path string) ([]byte, error) { return os.ReadFile(path) }

// host is the operating system's files and environment, for the skills (session.Host). It satisfies that interface without importing it.
type host struct{}

// NewHost returns the operating system's host.
func NewHost() host { return host{} }

type handle struct {
	f *os.File
}

func (h handle) Write(b []byte) (int, error) { return h.f.Write(b) }
func (h handle) Close() error                { return h.f.Close() }
func (h handle) Name() string                { return h.f.Name() }

// Discard closes the file and removes it.
func (h handle) Discard() error {
	cerr := h.f.Close()
	if err := os.Remove(h.f.Name()); err != nil {
		return err
	}
	_ = cerr // a file already closed is not a failure to discard it
	return nil
}

func (host) Stat(path string) (fs.FileInfo, error)  { return os.Stat(path) }
func (host) Lstat(path string) (fs.FileInfo, error) { return os.Lstat(path) }
func (host) ReadFile(path string) ([]byte, error)   { return os.ReadFile(path) }
func (host) Open(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// CreateExclusive creates the file for writing, mode 0600, and fails if the path exists.
func (host) CreateExclusive(path string) (interface {
	io.WriteCloser
	Name() string
	Discard() error
}, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	return handle{f}, nil
}

// CreateTemp creates a temporary file in dir with mode 0600 (os.CreateTemp already does; the mode is set again so it does not depend on that).
func (host) CreateTemp(dir, pattern string) (interface {
	io.WriteCloser
	Name() string
	Discard() error
}, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return handle{f}, nil
}

// Link makes a hard link; os.Link fails if the new path exists.
func (host) Link(oldPath, newPath string) error { return os.Link(oldPath, newPath) }

func (host) LookupEnv(key string) (string, bool) { return os.LookupEnv(key) }
