package session

import (
	"errors"
	"io"
	"io/fs"
)

// ErrNoHost is what a session without a host answers to every file operation: this session does not read or write files.
var ErrNoHost = errors.New("this session does not read or write files")

// Host is the machine's files and environment, as a skill needs them. The operating system's implementation is osfiles.NewHost, built by the
// composition root; a session without one answers every operation with ErrNoHost. The result types are interface literals so that an adapter
// satisfies Host without importing this package.
type Host interface {
	// Stat and Lstat return the file's info (Lstat does not follow a symbolic link) or an error that matches fs.ErrNotExist when there is no such path.
	Stat(path string) (fs.FileInfo, error)
	Lstat(path string) (fs.FileInfo, error)
	ReadFile(path string) ([]byte, error)
	// Open returns a reader the caller closes.
	Open(path string) (io.ReadCloser, error)
	// CreateExclusive creates a file for writing, mode 0600, and fails with an error matching fs.ErrExist if the path exists.
	CreateExclusive(path string) (interface {
		io.WriteCloser
		Name() string
		Discard() error
	}, error)
	// CreateTemp creates a temporary file, mode 0600, in dir. Discard closes the handle and removes the file; it is the only way a skill removes one.
	CreateTemp(dir, pattern string) (interface {
		io.WriteCloser
		Name() string
		Discard() error
	}, error)
	// Link makes a hard link and fails with an error matching fs.ErrExist if newPath exists.
	Link(oldPath, newPath string) error
	// LookupEnv reports whether the variable is set, and its value: a variable set to "" is set.
	LookupEnv(key string) (string, bool)
}

// NoHost is the host of a session that has none: every file operation fails with ErrNoHost and no variable is set.
func NoHost() Host { return noHost{} }

type noHost struct{}

type handle = interface {
	io.WriteCloser
	Name() string
	Discard() error
}

func (noHost) Stat(string) (fs.FileInfo, error)          { return nil, ErrNoHost }
func (noHost) Lstat(string) (fs.FileInfo, error)         { return nil, ErrNoHost }
func (noHost) ReadFile(string) ([]byte, error)           { return nil, ErrNoHost }
func (noHost) Open(string) (io.ReadCloser, error)        { return nil, ErrNoHost }
func (noHost) CreateExclusive(string) (handle, error)    { return nil, ErrNoHost }
func (noHost) CreateTemp(string, string) (handle, error) { return nil, ErrNoHost }
func (noHost) Link(string, string) error                 { return ErrNoHost }
func (noHost) LookupEnv(string) (string, bool)           { return "", false }

// HasHost reports whether h is a real host: not a nil interface and not the none-host. (A nil pointer of a host type is not detected.)
func HasHost(h Host) bool { _, none := h.(noHost); return h != nil && !none }
