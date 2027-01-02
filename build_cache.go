package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

// luccCacheVersion is bumped whenever the generated code layout or cache
// format changes; the generated C source is also part of every key, so a
// compiler change automatically invalidates native entries.
const luccCacheVersion = "lucc-cache-v2"

// Cache entries are self-validating: an 8-byte magic, a format version byte,
// the artifact kind, and a SHA-256 digest of the payload precede the payload.
// Entries written by older versions or damaged by disk/editor corruption are
// rejected (and removed) instead of being copied to build outputs.
const (
	cacheMagic         = "LUCCACH1"
	cacheFormatVersion = 1
	cacheHeaderFixed   = len(cacheMagic) + 1 + 1 + sha256.Size
)

// buildCache stores compiled artifacts keyed by compiler version, generated C
// source (which embeds the Lu source and all options), target and artifact
// kind. Entries live in .lu-cache by default and can be overridden with
// LU_CACHE_DIR or disabled with LU_NO_CACHE=1 / -no-cache.
type buildCache struct {
	dir     string
	enabled bool
}

func newBuildCache(noCache bool) *buildCache {
	if noCache || os.Getenv("LU_NO_CACHE") == "1" || os.Getenv("LU_NO_CACHE") == "true" {
		return &buildCache{enabled: false}
	}
	dir := os.Getenv("LU_CACHE_DIR")
	if dir == "" {
		dir = ".lu-cache"
	}
	return &buildCache{dir: dir, enabled: true}
}

func (c *buildCache) Key(kind string, payload []byte, extra ...string) string {
	h := sha256.New()
	h.Write([]byte(luccCacheVersion))
	h.Write([]byte{0})
	h.Write([]byte(kind))
	h.Write([]byte{0})
	h.Write([]byte(runtime.GOOS + "/" + runtime.GOARCH))
	h.Write([]byte{0})
	h.Write([]byte(os.Getenv("CC")))
	h.Write([]byte{0})
	for _, e := range extra {
		h.Write([]byte(e))
		h.Write([]byte{0})
	}
	h.Write([]byte{0})
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func (c *buildCache) entryPath(key string) string {
	return filepath.Join(c.dir, key+".bin")
}

// encodeCacheEntry wraps an artifact with the magic/version/kind/SHA-256
// header validated by Get.
func encodeCacheEntry(kind string, payload []byte) []byte {
	if len(kind) > 255 {
		kind = kind[:255]
	}
	h := sha256.Sum256(payload)
	out := make([]byte, 0, cacheHeaderFixed+len(kind)+len(payload))
	out = append(out, cacheMagic...)
	out = append(out, cacheFormatVersion, byte(len(kind)))
	out = append(out, kind...)
	out = append(out, h[:]...)
	out = append(out, payload...)
	return out
}

// decodeCacheEntry validates a cache entry for kind and returns its payload.
func decodeCacheEntry(data []byte, kind string) ([]byte, bool) {
	if len(data) < cacheHeaderFixed || string(data[:len(cacheMagic)]) != cacheMagic {
		return nil, false
	}
	off := len(cacheMagic)
	if data[off] != cacheFormatVersion {
		return nil, false
	}
	off++
	kindLen := int(data[off])
	off++
	if len(data) < cacheHeaderFixed+kindLen {
		return nil, false
	}
	if string(data[off:off+kindLen]) != kind {
		return nil, false
	}
	off += kindLen
	var want [sha256.Size]byte
	copy(want[:], data[off:off+sha256.Size])
	off += sha256.Size
	payload := data[off:]
	got := sha256.Sum256(payload)
	if got != want || len(payload) == 0 {
		return nil, false
	}
	return payload, true
}

// Get copies a cached artifact to outPath, reporting whether a valid entry was
// present. Corrupted/incompatible entries are ignored and removed so the
// caller rebuilds and replaces them.
func (c *buildCache) Get(key, kind, outPath string) bool {
	if c == nil || !c.enabled {
		return false
	}
	entry := c.entryPath(key)
	data, err := os.ReadFile(entry)
	if err != nil {
		return false
	}
	payload, ok := decodeCacheEntry(data, kind)
	if !ok {
		_ = os.Remove(entry)
		return false
	}
	dir := filepath.Dir(outPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	tmp, err := os.CreateTemp(dir, ".lucc-cache-*")
	if err != nil {
		return false
	}
	tmpName := tmp.Name()
	ok = true
	if _, err := tmp.Write(payload); err != nil {
		ok = false
	}
	if err := tmp.Close(); err != nil {
		ok = false
	}
	if !ok {
		os.Remove(tmpName)
		return false
	}
	_ = os.Chmod(tmpName, 0o755)
	if err := os.Rename(tmpName, outPath); err != nil {
		os.Remove(tmpName)
		return false
	}
	return true
}

// Put stores the artifact at srcPath under key. Failures are non-fatal: the
// cache is a best-effort optimization.
func (c *buildCache) Put(key, kind, srcPath string) error {
	if c == nil || !c.enabled {
		return nil
	}
	data, err := os.ReadFile(srcPath)
	if err != nil || len(data) == 0 {
		return err
	}
	entry := encodeCacheEntry(kind, data)
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, "tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(entry); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	final := c.entryPath(key)
	if err := os.Rename(tmpName, final); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// compileCCached compiles generated C using the build cache when enabled.
func compileCCached(csrc, outPath string, shared bool, target string, cache *buildCache) error {
	if cache == nil || !cache.enabled {
		return compileC(csrc, outPath, shared)
	}
	key := cache.Key("native", []byte(csrc),
		"shared="+strconv.FormatBool(shared),
		"target="+target)
	if cache.Get(key, "native", outPath) {
		return nil
	}
	if err := compileC(csrc, outPath, shared); err != nil {
		return err
	}
	_ = cache.Put(key, "native", outPath)
	return nil
}
