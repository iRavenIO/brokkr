package bundle

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
)

// Write writes the files into a folder that must not exist yet, and then checks the folder. When it fails, the
// folder is gone again.
func Write(files []File, folder string) error {
	list, err := ListOf(files)
	if err != nil {
		return err
	}
	return write(files, Digest(list), folder)
}

func write(files []File, digest, folder string) (err error) {
	// With a "/" at its end the name of a link stands for what the link points to.
	folder = filepath.Clean(folder)
	if err := os.Mkdir(folder, 0o755); err != nil {
		return fmt.Errorf("write the bundle: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(folder))
		}
	}()
	root, err := os.OpenRoot(folder)
	if err != nil {
		return fmt.Errorf("write the bundle: %w", err)
	}
	defer root.Close()
	for _, f := range files {
		if err := writeFile(root, f); err != nil {
			return fmt.Errorf("write the bundle: %w", err)
		}
	}
	return Check(folder, digest)
}

func writeFile(root *os.Root, f File) error {
	if err := root.MkdirAll(filepath.FromSlash(path.Dir(f.Path)), 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if f.Runs() {
		mode = 0o755
	}
	out, err := root.OpenFile(filepath.FromSlash(f.Path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = out.Write(f.Content)
	return errors.Join(err, out.Close())
}
