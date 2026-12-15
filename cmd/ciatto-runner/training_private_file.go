package main

import (
	"errors"
	"io"
	"os"
)

// Read and validate the same file descriptor, and enforce the byte budget
// on the actual read. Training directories remain trusted local storage.
func readPrivateTrainingFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit || limit < 0 {
		return nil, errors.New("unsafe private training file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() || opened.Mode().Perm()&0077 != 0 || opened.Size() > limit {
		return nil, errors.New("private training file changed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("private training file exceeds limit")
	}
	return raw, nil
}
