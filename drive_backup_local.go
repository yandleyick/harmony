package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yandleyick/harmony/driveapi"
)

// The private createLocal method prevents a cloud client from satisfying
// this interface. Only ciphertext files in this one directory may be rotated.
type backupStorage interface {
	GenerateID(context.Context) (string, error)
	Put(context.Context, string, string, string, string, int64) (string, error)
	Delete(context.Context, string) error
	List(context.Context, string) ([]driveapi.Object, error)
	createLocal(folder, id string) (*os.File, func(), error)
}

type backupDisk struct {
	folder string
	info   os.FileInfo
}

var backupPathError = errors.New("use a private absolute local directory and regular files without symlinks")

func backupPathCheck(path string) error {
	if !filepath.IsAbs(path) || strings.HasPrefix(filepath.VolumeName(path), `\\`) {
		return backupPathError
	}
	for path = filepath.Clean(path); ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return backupPathError
		}
		if filepath.Dir(path) == path {
			return nil
		}
	}
}

func openBackupStorage(folder string) (backupStorage, error) {
	folder = filepath.Clean(folder)
	if filepath.Dir(folder) == folder {
		return nil, backupPathError
	}
	if err := backupPathCheck(filepath.Dir(folder)); err != nil {
		return nil, err
	}
	if err := os.Mkdir(folder, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	info, err := os.Lstat(folder)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, backupPathError
	}
	return &backupDisk{folder, info}, nil
}

func (d *backupDisk) open(folder string) (*os.Root, error) {
	if filepath.Clean(folder) != d.folder {
		return nil, backupPathError
	}
	if err := backupPathCheck(d.folder); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(d.folder)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(info, d.info) || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		root.Close()
		return nil, backupPathError
	}
	return root, nil
}

func (d *backupDisk) GenerateID(ctx context.Context) (string, error) { return id(), ctx.Err() }

func (d *backupDisk) createLocal(folder, id string) (*os.File, func(), error) {
	if !validID(id) {
		return nil, nil, backupPathError
	}
	root, err := d.open(folder)
	if err != nil {
		return nil, nil, err
	}
	name := ".pending-" + id + ".age"
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	cleanup := func() { _ = f.Close(); _ = root.Remove(name); _ = root.Close() }
	return f, cleanup, nil
}

// Only generated single-component names reach this helper.
func backupRegular(root *os.Root, name string) (*os.File, os.FileInfo, error) {
	if filepath.Base(name) != name || name == "." || name == ".." {
		return nil, nil, backupPathError
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, backupPathError
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		f.Close()
		return nil, nil, backupPathError
	}
	return f, info, nil
}

type backupReader struct {
	ctx context.Context
	src io.Reader
}

func (r backupReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

const ageMagic = "age-encryption.org/v1\n"

func checkBackupFile(ctx context.Context, f *os.File, size int64) (string, error) {
	if size <= int64(len(ageMagic)) || size > backupCeiling {
		return "", backupInvalid
	}
	var header [len(ageMagic)]byte
	if _, err := f.ReadAt(header[:], 0); err != nil || string(header[:]) != ageMagic {
		return "", backupInvalid
	}
	h := sha256.New()
	n, err := io.Copy(h, backupReader{ctx, io.LimitReader(f, size+1)})
	if err != nil {
		return "", err
	}
	if n != size {
		return "", backupInvalid
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (d *backupDisk) Put(ctx context.Context, id, folder, name, path string, size int64) (string, error) {
	src := ".pending-" + id + ".age"
	if !validID(id) || path != filepath.Join(d.folder, src) {
		return "", backupPathError
	}
	root, err := d.open(folder)
	if err != nil {
		return "", err
	}
	defer root.Close()
	f, info, err := backupRegular(root, src)
	if err != nil {
		return "", err
	}
	sum, err := checkBackupFile(ctx, f, size)
	f.Close()
	if err != nil {
		return "", err
	}
	if info.Size() != size || !backupObject(driveapi.Object{ID: name, Name: name, SHA256: sum, Size: size}) {
		return "", backupInvalid
	}
	if _, err = root.Lstat(name); !errors.Is(err, os.ErrNotExist) {
		return "", backupPathError
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = root.Rename(src, name); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		dir, err := root.Open(".")
		if err != nil {
			return "", err
		}
		defer dir.Close()
		if err = dir.Sync(); err != nil {
			return "", err
		}
	}
	return sum, nil
}

func (d *backupDisk) Delete(ctx context.Context, name string) error {
	// Re-check the digest and name before unlinking any older snapshot.
	if !strings.HasPrefix(name, backupPrefix) || !strings.HasSuffix(name, ".age") {
		return backupPathError
	}
	root, err := d.open(d.folder)
	if err != nil {
		return err
	}
	defer root.Close()
	f, info, err := backupRegular(root, name)
	if err != nil {
		return err
	}
	sum, err := checkBackupFile(ctx, f, info.Size())
	f.Close()
	if err != nil {
		return err
	}
	if !backupObject(driveapi.Object{ID: name, Name: name, SHA256: sum, Size: info.Size()}) {
		return backupInvalid
	}
	cur, err := root.Lstat(name)
	if err != nil || !os.SameFile(info, cur) {
		return backupPathError
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	return root.Remove(name)
}

func (d *backupDisk) List(ctx context.Context, folder string) ([]driveapi.Object, error) {
	root, err := d.open(folder)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	var out []driveapi.Object
	for {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := dir.ReadDir(128)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(entries)+len(out) > 4096 {
			return nil, errors.New("too many files in dedicated backup folder")
		}
		for _, ent := range entries {
			info, err := root.Lstat(ent.Name())
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				return nil, backupPathError
			}
			obj := driveapi.Object{ID: ent.Name(), Name: ent.Name(), Size: info.Size(), Created: info.ModTime()}
			if strings.HasPrefix(obj.Name, backupPrefix) && strings.HasSuffix(obj.Name, ".age") {
				_, obj.SHA256, _ = strings.Cut(strings.TrimSuffix(strings.TrimPrefix(obj.Name, backupPrefix), ".age"), "-")
				if backupObject(obj) {
					f, _, err := backupRegular(root, obj.Name)
					if err != nil {
						return nil, err
					}
					sum, err := checkBackupFile(ctx, f, obj.Size)
					f.Close()
					if err != nil {
						return nil, err
					}
					if obj.SHA256 != sum {
						return nil, errors.New("backup digest mismatch, inspect the local copy")
					}
					obj.Created = backupTime(obj)
				}
			}
			out = append(out, obj)
		}
	}
	return out, nil
}
