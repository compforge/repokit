package tsenv

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	cg "github.com/compforge/codegraph"
	"github.com/compforge/repokit/toolkit/go/internal/project"
	"github.com/tidwall/pretty"
)

const (
	maxBytes   = 64 << 20
	maxFiles   = 10000
	maxEntries = 100000
)

type entry struct {
	info fs.FileInfo
	text string
}

// Cache retains at most one refresh's library files. New captures always
// re-resolve packages so that removed links and changed lockfiles take effect.
type Cache struct {
	mu    sync.Mutex
	files map[string]entry
}

// Report records one installation directory in a working-tree view.
type Report struct {
	Bin         string `json:"bin,omitempty"`
	Packages    int    `json:"packages"`
	BunPackages int    `json:"bunPackages"`
	Files       int    `json:"files"`
	ReusedFiles int    `json:"reusedFiles"`
	Skipped     string `json:"skipped,omitempty"`
}

type build struct {
	report                 Report
	previous, current      map[string]entry
	bytes, entries, reused int
	library                cg.TypeScriptLibrary
	roots                  map[string]string
}

var errLimit = errors.New("TypeScript dependency limit exceeded")

func (b *build) read(pkg *os.Root, file string, info fs.FileInfo) (string, error) {
	if !info.Mode().IsRegular() {
		return "", fs.ErrInvalid
	}
	if info.Size() > int64(maxBytes-b.bytes) || len(b.current) >= maxFiles {
		return "", errLimit
	}
	b.bytes += int(info.Size())
	key := filepath.Join(pkg.Name(), file)
	e, ok := b.previous[key]
	if !ok || !os.SameFile(info, e.info) || info.Size() != e.info.Size() || !info.ModTime().Equal(e.info.ModTime()) {
		f, err := pkg.Open(filepath.FromSlash(file))
		if err != nil {
			return "", err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
		if err != nil {
			return "", err
		}
		if int64(len(data)) != info.Size() {
			return "", fs.ErrInvalid
		}
		e = entry{info, string(data)}
	} else {
		b.reused++
	}
	b.current[key] = e
	return e.text, nil
}

func (b *build) add(ctx context.Context, pkg *os.Root, name, pin string, ambient, follow bool) ([]string, error) {
	defer pkg.Close()
	b.reused = 0
	info, err := pkg.Lstat("package.json")
	if err != nil {
		return nil, err
	}
	data, err := b.read(pkg, "package.json", info)
	if err != nil {
		return nil, err
	}
	var m manifest
	if json.Unmarshal([]byte(data), &m) != nil || m.Name != name || pin != "" && m.Version != pin {
		return nil, fs.ErrInvalid
	}
	files := map[string]string{}
	hasDeclarations := false
	err = fs.WalkDir(pkg.FS(), ".", func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		b.entries++
		if b.entries > maxEntries {
			return errLimit
		}
		if d.IsDir() {
			if d.Name() == "node_modules" || file != "." && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if file == "package.json" || !fs.ValidPath(file) || !d.Type().IsRegular() || strings.Contains(file, "\\") {
			return nil
		}
		if d.Name() != "package.json" && !strings.HasSuffix(file, ".d.ts") && !strings.HasSuffix(file, ".d.mts") && !strings.HasSuffix(file, ".d.cts") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		text, err := b.read(pkg, file, info)
		if err != nil {
			return err
		}
		if d.Name() != "package.json" {
			hasDeclarations = true
		}
		files[name+"/"+file] = text
		return nil
	})
	if err != nil || !hasDeclarations {
		return nil, err
	}
	files[name+"/package.json"] = data
	maps.Copy(b.library.Files, files)
	if ambient {
		for _, file := range []string{m.Types, m.Typings, "index.d.ts"} {
			root := path.Join(name, file)
			if _, ok := files[root]; ok && path.Base(root) != "package.json" {
				b.roots[name] = root
				break
			}
		}
	}
	b.report.ReusedFiles += b.reused
	b.report.Packages++
	if pin != "" {
		b.report.BunPackages++
	}
	if !follow {
		return nil, nil
	}
	return slices.Sorted(maps.Keys(m.Dependencies)), nil
}

// Load returns libraries by component root and one report per installation.
// +spec=Only manifest dependencies can supply external declarations. The Bun
// cache requires an exact lockfile identity. No install or package code runs.
// +link=repo://docs/view.md
func (c *Cache) Load(ctx context.Context, checkout string, layout project.Repository, files map[string][]byte) (map[string]*cg.TypeScriptLibrary, []Report, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	plans := discover(layout, files)
	b := build{previous: c.files, current: map[string]entry{}}
	c.files = nil
	if len(plans) == 0 {
		return nil, nil, nil
	}
	repo, err := os.OpenRoot(checkout)
	if err != nil {
		return nil, nil, err
	}
	defer repo.Close()
	libraries := map[string]*cg.TypeScriptLibrary{}
	var reports []Report
	// The refresh budget and file cache span all bins. Only virtual package
	// paths and ambient roots are local to the current installation.
	for _, p := range plans {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		b.report = Report{Bin: p.bin}
		b.library = cg.TypeScriptLibrary{Files: map[string]string{}}
		b.roots = map[string]string{}
		err := b.loadBin(ctx, repo, p, files)
		if errors.Is(err, errLimit) {
			b.report = Report{Bin: p.bin, Skipped: errLimit.Error()}
		} else if err != nil {
			return nil, nil, err
		} else if len(b.library.Files) == 0 {
			b.report.Skipped = "no local declarations"
		} else {
			b.report.Files = len(b.library.Files)
			for root, types := range p.components {
				library := b.library
				for name, entry := range b.roots {
					if ambient(name, types) {
						library.Roots = append(library.Roots, entry)
					}
				}
				slices.Sort(library.Roots)
				libraries[root] = &library
			}
		}
		slog.DebugContext(ctx, "TypeScript declarations inspected", "bin", p.bin, "components", len(p.components), "files", b.report.Files, "skipped", b.report.Skipped)
		reports = append(reports, b.report)
	}
	c.files = b.current
	return libraries, reports, nil
}

func (b *build) loadBin(ctx context.Context, repo *os.Root, p *plan, files map[string][]byte) error {
	var l locations
	l.installed, _ = repo.OpenRoot(filepath.FromSlash(p.bin))
	if l.installed != nil {
		defer l.installed.Close()
	}
	lock := files[path.Join(path.Dir(p.bin), "bun.lock")]
	if len(lock) > 0 && json.Unmarshal(pretty.Spec(lock), &l.lock) == nil {
		l.bun, _ = bunCache()
		if l.bun != nil {
			defer l.bun.Close()
		}
	}
	// Follow dependencies of ambient types first. Limit ordinary imports to
	// direct packages to avoid walking the full runtime dependency tree.
	var ambient, direct []string
	for _, name := range p.names {
		if p.roots[name] {
			ambient = append(ambient, name)
		} else {
			direct = append(direct, name)
		}
	}
	seen := p.local
	for len(ambient)+len(direct) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		var name string
		follow := len(ambient) > 0
		if follow {
			name, ambient = ambient[0], ambient[1:]
		} else {
			name, direct = direct[0], direct[1:]
		}
		if seen[name] || !packageName.MatchString(name) {
			continue
		}
		seen[name] = true
		pkg, pin := l.find(name)
		if pkg == nil {
			continue
		}
		deps, err := b.add(ctx, pkg, name, pin, p.roots[name], follow)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, errLimit) {
			return err
		}
		if err != nil {
			continue
		}
		ambient = append(ambient, deps...)
	}
	return nil
}
