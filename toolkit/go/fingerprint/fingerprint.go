// Package fingerprint defines deterministic identities for caller-selected inputs.
package fingerprint

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"slices"
)

// Fingerprint is a SHA-256 digest in lowercase hex. The empty value grants no identity.
type Fingerprint string

// Fingerprinter defines input equivalence for its consumer.
type Fingerprinter[T any] interface {
	Fingerprint(T) (Fingerprint, error)
}

func Bytes(data []byte) Fingerprint {
	sum := sha256.Sum256(data)
	return Fingerprint(hex.EncodeToString(sum[:]))
}

// Length framing distinguishes adjacent fields even for arbitrary path bytes.
func writeField(h hash.Hash, s string) {
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(len(s)))
	h.Write(size[:])
	h.Write([]byte(s))
}

// Combine preserves the order of the supplied identities.
func Combine(parts ...Fingerprint) Fingerprint {
	h := sha256.New()
	writeField(h, "combine/v1")
	for _, part := range parts {
		writeField(h, string(part))
	}
	return Fingerprint(hex.EncodeToString(h.Sum(nil)))
}

// DocumentDigest identifies one material by its path, kind and precomputed digest.
type DocumentDigest struct {
	Path, Kind, Digest string
}

// Documents is independent of traversal order and does not mutate the caller's slice.
func Documents(docs []DocumentDigest) Fingerprint {
	compare := func(a, b DocumentDigest) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Digest, b.Digest))
	}
	if !slices.IsSortedFunc(docs, compare) {
		docs = slices.Clone(docs)
		slices.SortFunc(docs, compare)
	}
	h := sha256.New()
	writeField(h, "documents/v1")
	for _, d := range docs {
		writeField(h, d.Path)
		writeField(h, d.Kind)
		writeField(h, d.Digest)
	}
	return Fingerprint(hex.EncodeToString(h.Sum(nil)))
}
