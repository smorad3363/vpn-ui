package service

import (
	"archive/zip"
	"compress/flate"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func writeRecoveryZIP(output io.Writer, inv recoveryInventory) error {
	archive := zip.NewWriter(output)
	archive.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestCompression) })
	for i := range inv.manifest.Files {
		entry := &inv.manifest.Files[i]
		member, err := archive.Create(entry.Name)
		if err != nil {
			return err
		}
		source, err := os.Open(inv.sources[entry.Path])
		if err != nil {
			return err
		}
		digest := sha256.New()
		n, err := io.Copy(io.MultiWriter(member, digest), io.LimitReader(source, entry.Size+1))
		if err := errors.Join(err, source.Close()); err != nil {
			return err
		}
		if n != entry.Size {
			return fmt.Errorf("file changed while creating backup: %q", entry.Path)
		}
		entry.SHA256 = hex.EncodeToString(digest.Sum(nil))
	}
	member, err := archive.Create("manifest.json")
	if err != nil {
		return err
	}
	if err := json.NewEncoder(member).Encode(inv.manifest); err != nil {
		return err
	}
	return archive.Close()
}

func readRecoveryZIP(input io.Reader, staging string) (RecoveryManifest, error) {
	var manifest RecoveryManifest
	file, err := os.OpenFile(filepath.Join(staging, "bundle.zip"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return manifest, err
	}
	defer file.Close()

	size, err := io.Copy(file, io.LimitReader(input, recoveryRestoreLimit+1))
	if err != nil {
		return manifest, err
	}
	if size > recoveryRestoreLimit {
		return manifest, errors.New("backup archive exceeds size limit")
	}
	// Our ZIP files end with a comment-free central directory record.
	var end [22]byte
	if _, err := file.ReadAt(end[:], size-int64(len(end))); err != nil ||
		string(end[:4]) != "PK\x05\x06" || end[20] != 0 || end[21] != 0 {
		return manifest, errors.New("incomplete ZIP archive or unexpected trailing data")
	}
	archive, err := zip.NewReader(file, size)
	if err != nil {
		return manifest, err
	}
	if len(archive.File) < 2 || len(archive.File) > recoveryFileLimit+1 {
		return manifest, errors.New("invalid backup archive entry count")
	}

	extracted := make(map[string]RecoveryFile, len(archive.File)-1)
	left := uint64(recoveryRestoreLimit)
	for i, entry := range archive.File {
		if !entry.Mode().IsRegular() || entry.UncompressedSize64 > left {
			return manifest, errors.New("invalid backup archive entry")
		}
		left -= entry.UncompressedSize64
		if i == len(archive.File)-1 {
			if entry.Name != "manifest.json" || entry.UncompressedSize64 > recoveryManifestLimit {
				return manifest, errors.New("invalid backup manifest entry")
			}
			reader, err := entry.Open()
			if err != nil {
				return manifest, err
			}
			data, err := io.ReadAll(io.LimitReader(reader, recoveryManifestLimit+1))
			if err := errors.Join(err, reader.Close()); err != nil {
				return manifest, err
			}
			if uint64(len(data)) != entry.UncompressedSize64 {
				return manifest, errors.New("invalid backup manifest size")
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				return manifest, err
			}
			continue
		}
		if entry.Name != fmt.Sprintf("files/%06d", i+1) {
			return manifest, errors.New("invalid backup entry order")
		}
		reader, err := entry.Open()
		if err != nil {
			return manifest, err
		}
		result, err := extractRecoveryFile(staging, entry.Name, io.LimitReader(reader, int64(entry.UncompressedSize64)+1))
		if err := errors.Join(err, reader.Close()); err != nil {
			return manifest, err
		}
		if uint64(result.Size) != entry.UncompressedSize64 {
			return manifest, errors.New("invalid backup file size")
		}
		extracted[entry.Name] = result
	}
	return manifest, validateRecoveryInventory(manifest, extracted, staging)
}
