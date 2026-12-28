package bundle

import (
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Check says whether the folder holds exactly the files that the digest names. The error is a *Refusal when a file
// is changed, missing or added, or when something in the folder is not a plain file. Folders have no part in the
// digest, so an empty one is not seen.
func Check(folder, digest string) error {
	folder = filepath.Clean(folder)
	info, err := os.Lstat(folder)
	if err != nil {
		return fmt.Errorf("check the folder: %w", err)
	}
	if !info.IsDir() {
		return refuse("", NotPlainFile)
	}
	root, err := os.OpenRoot(folder)
	if err != nil {
		return fmt.Errorf("check the folder: %w", err)
	}
	defer root.Close()
	var lines []line
	err = fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("check the folder: %w", err)
		}
		if entry.IsDir() {
			return nil
		}
		if err := checkPath(path); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return refuse(path, NotPlainFile)
		}
		sum, err := sumOf(root, path, entry)
		if err != nil {
			return err
		}
		lines = append(lines, line{path: path, sum: sum})
		return nil
	})
	if err != nil {
		return err
	}
	list, err := listOf(lines)
	if err != nil {
		return err
	}
	if Digest(list) != digest {
		return refuse("", DigestDiffers)
	}
	return nil
}

func sumOf(root *os.Root, path string, entry fs.DirEntry) (sum [sha256.Size]byte, err error) {
	before, err := entry.Info()
	if err != nil {
		return sum, fmt.Errorf("check the folder: %w", err)
	}
	file, err := root.Open(filepath.FromSlash(path))
	if err != nil {
		return sum, fmt.Errorf("check the folder: %w", err)
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil {
		return sum, fmt.Errorf("check the folder: %w", err)
	}
	if !os.SameFile(before, after) {
		return sum, refuse(path, NotPlainFile)
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return sum, fmt.Errorf("check the folder: %w", err)
	}
	return [sha256.Size]byte(hash.Sum(nil)), nil
}
