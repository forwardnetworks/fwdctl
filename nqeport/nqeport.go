// Package nqeport is the port through which the NQE checker reads files: a query's imported modules and a project's settings. The checker
// declares what it needs and the command line supplies it, so the checker itself starts no process and opens no file.
package nqeport

// Files is read access to files by operating-system path. An implementation is safe for concurrent use.
type Files interface {
	// IsFile says the path can be reached, following symbolic links, and is not a directory. A device or a pipe is a file. It does not read.
	IsFile(path string) bool
	// ReadFile returns the whole content of a file.
	ReadFile(path string) ([]byte, error)
}
