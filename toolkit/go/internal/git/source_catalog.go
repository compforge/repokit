package git

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/compforge/repokit/toolkit/go/internal/git/process"
)

var ErrSnapshotChanged = errors.New("snapshot changed")

// SourceCatalog separates discovery from reading. The serial query owns all
// returned bytes. Repeated reads of a document share its first observation.
// +link=repo://docs/codegraph.md
type SourceCatalog struct {
	repo    *Repository
	staged  bool
	head    string
	blobs   *process.BlobReader
	entries map[string]sourceEntry
	read    map[string][]byte
	total   int64
	id      string
}

type sourceEntry struct {
	size int64
	oid  string
	info os.FileInfo
}

// OpenSources pins blob IDs for Git inputs and records working-tree metadata.
// The catalog is bounded separately from the set of documents actually read.
func (r *Repository) OpenSources(ctx context.Context, head string, staged bool) (*SourceCatalog, error) {
	c := &SourceCatalog{repo: r, head: head, staged: staged, read: make(map[string][]byte)}
	if head != "" || staged {
		reader, err := process.OpenBlobReader(ctx, r.Root)
		if err != nil {
			return nil, err
		}
		c.blobs = reader
	}
	entries, id, err := c.list(ctx)
	if err != nil {
		c.Close()
		return nil, err
	}
	c.entries, c.id = entries, id
	return c, nil
}

func (c *SourceCatalog) Close() error {
	if c.blobs != nil {
		return c.blobs.Close()
	}
	return nil
}

func (c *SourceCatalog) ID() string { return c.id }
func (c *SourceCatalog) Len() int   { return len(c.entries) }

func (c *SourceCatalog) Files(yield func(string, int64) bool) {
	for name, entry := range c.entries {
		if !yield(name, entry.size) {
			return
		}
	}
}

func (c *SourceCatalog) Stats() (int, int64) { return len(c.read), c.total }

func (c *SourceCatalog) list(ctx context.Context) (map[string]sourceEntry, string, error) {
	files, err := c.repo.catalogEntries(ctx, c.head, c.staged, func(string) bool { return false })
	if err != nil {
		return nil, "", err
	}
	const maxPaths = 100_000
	if len(files) > maxPaths {
		return nil, "", fmt.Errorf("source catalog exceeds %d paths", maxPaths)
	}
	entries := make(map[string]sourceEntry, len(files))
	h := sha256.New()
	checked := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		file := files[name]
		if c.blobs != nil {
			// The object ID already identifies the size during index verification.
			size := c.entries[name].size
			if c.entries == nil {
				size, err = c.blobs.Size(file)
				if err != nil {
					return nil, "", err
				}
			}
			entries[name] = sourceEntry{oid: file.OID, size: size}
			fmt.Fprintf(h, "blob %q %s\n", name, file.OID)
			continue
		}
		full := filepath.Join(c.repo.Root, filepath.FromSlash(name))
		dir := filepath.Dir(full)
		if _, ok := checked[dir]; !ok {
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil && !os.IsNotExist(err) {
				return nil, "", err
			}
			checked[dir] = err == nil && resolved == dir
		}
		if !checked[dir] {
			continue
		}
		info, err := os.Lstat(full)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		entries[name] = sourceEntry{size: info.Size(), info: info}
		fmt.Fprintf(h, "file %q %d %d\n", name, info.Size(), info.ModTime().UnixNano())
	}
	return entries, fmt.Sprintf("catalog:sha256:%x", h.Sum(nil)), nil
}

// +spec=Apply capture budgets to unique reads, including manifests and ignore files.
func (c *SourceCatalog) Read(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if data, ok := c.read[name]; ok {
		return data, nil
	}
	entry, ok := c.entries[name]
	if !ok {
		return nil, fmt.Errorf("%s: %w", name, fs.ErrNotExist)
	}
	if entry.size > maxFileBytes {
		return nil, fmt.Errorf("file %q exceeds the snapshot file byte limit", name)
	}
	if err := c.repo.CheckFileCount(len(c.read) + 1); err != nil {
		return nil, err
	}
	if err := c.repo.CheckSnapshotBytes(c.total + entry.size); err != nil {
		return nil, err
	}
	var data []byte
	var err error
	if c.blobs != nil {
		data, err = c.blobs.Read(process.Blob{Name: name, OID: entry.oid}, entry.size)
	} else {
		data, err = c.workingBytes(ctx, name, entry)
	}
	if err != nil {
		return nil, fmt.Errorf("read source %q: %w", name, err)
	}
	c.read[name] = data
	c.total += entry.size
	return data, nil
}

func (c *SourceCatalog) workingBytes(ctx context.Context, name string, entry sourceEntry) ([]byte, error) {
	f, err := os.OpenInRoot(c.repo.Root, filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !os.SameFile(entry.info, info) || info.Size() != entry.size || !info.ModTime().Equal(entry.info.ModTime()) {
		return nil, fmt.Errorf("%w at %q", ErrSnapshotChanged, name)
	}
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx: ctx, reader: f}, entry.size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != entry.size {
		return nil, fmt.Errorf("%w at %q", ErrSnapshotChanged, name)
	}
	return data, nil
}

// Verify rechecks the mutable catalog and compares the bytes that actually
// supplied evidence. Metadata alone cannot detect a same-size rewrite.
// +link=repo://docs/codegraph.md
func (c *SourceCatalog) Verify(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.head != "" {
		return nil
	}
	_, id, err := c.list(ctx)
	if err != nil {
		return err
	}
	if id != c.id {
		return fmt.Errorf("%w during call analysis", ErrSnapshotChanged)
	}
	if c.staged {
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(c.read)) {
		data, err := c.workingBytes(ctx, name, c.entries[name])
		if err != nil {
			return fmt.Errorf("verify %q: %w", name, err)
		}
		if !bytes.Equal(data, c.read[name]) {
			return fmt.Errorf("%w at %q", ErrSnapshotChanged, name)
		}
	}
	return ctx.Err()
}
