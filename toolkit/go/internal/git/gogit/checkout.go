package gogit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/filesystem"
	"github.com/go-git/go-git/v6/storage/filesystem/dotgit"
)

// RegisteredPaths reads only a checkout already present in a live Git inventory.
// +spec=The shared directory must agree with Git's registered primary checkout.
func RegisteredPaths(root, primary string) (gitDir, commonDir string, err error) {
	if !filepath.IsAbs(root) || !filepath.IsAbs(primary) {
		return "", "", errors.ErrUnsupported
	}
	dot, err := os.Lstat(filepath.Join(root, ".git"))
	if err != nil || (!dot.IsDir() && (!dot.Mode().IsRegular() || dot.Size() > 4096)) {
		return "", "", errors.ErrUnsupported
	}
	repo, err := git.PlainOpen(root)
	if err != nil {
		return "", "", errors.ErrUnsupported
	}
	defer repo.Close()
	store, ok := repo.Storer.(*filesystem.Storage)
	if !ok {
		return "", "", errors.ErrUnsupported
	}
	fs, ok := store.Filesystem().(*dotgit.RepositoryFilesystem)
	if !ok {
		return "", "", errors.ErrUnsupported
	}
	// go-git drops Raw when merging config.worktree. Inspect both layers so
	// that an include or a worktree override in either one routes back to Git.
	if !standardCheckoutConfig(fs, "config") || !standardCheckoutConfig(fs, "config.worktree") {
		return "", "", errors.ErrUnsupported
	}
	gitDir = fs.Root()
	commonDir = gitDir
	if shared := fs.CommonFilesystem(); shared != nil {
		commonDir = shared.Root()
	}
	if commonDir != filepath.Join(primary, ".git") || (root == primary) != (gitDir == commonDir) {
		return "", "", errors.ErrUnsupported
	}
	if gitDir != commonDir {
		// A stale registration may now point at a different checkout of the same repository.
		if filepath.Dir(gitDir) != filepath.Join(commonDir, "worktrees") {
			return "", "", errors.ErrUnsupported
		}
		backlink, err := os.ReadFile(filepath.Join(gitDir, "gitdir"))
		if err != nil || strings.TrimSuffix(string(backlink), "\n") != filepath.Join(root, ".git") {
			return "", "", errors.ErrUnsupported
		}
	}
	for _, dir := range []string{gitDir, commonDir} {
		if resolved, err := filepath.EvalSymlinks(dir); err != nil || resolved != dir {
			return "", "", errors.ErrUnsupported
		}
	}
	return gitDir, commonDir, nil
}

func standardCheckoutConfig(fs *dotgit.RepositoryFilesystem, name string) bool {
	f, err := fs.Open(name)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	defer f.Close()
	cfg, err := config.ReadConfig(f)
	return err == nil && !cfg.Core.IsBare && cfg.Core.Worktree == "" &&
		!cfg.Raw.HasSection("include") && !cfg.Raw.HasSection("includeIf")
}

// AttachedHead uses the worktree-local HEAD and the shared branch store.
// Unusual HEAD representations and symbolic chains retain Git's native semantics.
func (reader *RefReader) AttachedHead(ctx context.Context) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	path := filepath.Join(reader.gitDir, "HEAD")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return "", "", errors.ErrUnsupported
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", "", errors.ErrUnsupported
	}
	ref, ok := strings.CutPrefix(strings.TrimSuffix(string(raw), "\n"), "ref: refs/heads/")
	if !ok || !ValidBranchName(ref) {
		return "", "", errors.ErrUnsupported
	}
	sha, _, err := reader.BranchCommit(ctx, ref)
	return "refs/heads/" + ref, sha, err
}

// CommitMetadata observes the effective tree and parents. Git handles
// history overrides, including shallow boundaries, grafts and replacement refs.
func (reader *RefReader) CommitMetadata(ctx context.Context, sha string) (string, []string, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	hash, valid := plumbing.FromHex(sha)
	if !valid || len(sha) != 40 || hash.String() != sha {
		return "", nil, errors.ErrUnsupported
	}
	for _, name := range []string{"shallow", "info/grafts"} {
		if _, err := os.Lstat(filepath.Join(reader.commonDir, name)); !errors.Is(err, os.ErrNotExist) {
			return "", nil, errors.ErrUnsupported
		}
	}
	defer reader.store.CloseIdleDescriptors()
	commit, err := reader.ordinaryCommit(hash)
	if err != nil {
		return "", nil, err
	}
	parents := make([]string, len(commit.ParentHashes))
	for i, parent := range commit.ParentHashes {
		// Native git show parses immediate parents even with --no-patch.
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		if _, err := reader.ordinaryCommit(parent); err != nil {
			return "", nil, err
		}
		parents[i] = parent.String()
	}
	return commit.TreeHash.String(), parents, ctx.Err()
}

// The SDK decodes the whole message. Delegate unusually large commits to Git.
func (reader *RefReader) ordinaryCommit(hash plumbing.Hash) (*object.Commit, error) {
	if _, err := reader.store.Reference(plumbing.ReferenceName("refs/replace/" + hash.String())); !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return nil, errors.ErrUnsupported
	}
	encoded, err := reader.store.EncodedObject(plumbing.CommitObject, hash)
	if err != nil || encoded.Size() > 1<<20 {
		return nil, errors.ErrUnsupported
	}
	commit, err := object.DecodeCommit(reader.store, encoded)
	if err != nil {
		return nil, errors.ErrUnsupported
	}
	return commit, nil
}
