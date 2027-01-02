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
const luccCacheVersion = "lucc-cache-v1"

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

// Get copies a cached artifact to outPath, reporting whether it was present.
func (c *buildCache) Get(key, outPath string) bool {
	if c == nil || !c.enabled {
		return false
	}
	data, err := os.ReadFile(c.entryPath(key))
	if err != nil || len(data) == 0 {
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
	ok := true
	if _, err := tmp.Write(data); err != nil {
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
		_ = os.Remove(outPath)
		if err2 := os.Rename(tmpName, outPath); err2 != nil {
			os.Remove(tmpName)
			return false
		}
	}
	return true
}

// Put stores the artifact at srcPath under key. Failures are non-fatal: the
// cache is a best-effort optimization.
func (c *buildCache) Put(key, srcPath string) error {
	if c == nil || !c.enabled {
		return nil
	}
	data, err := os.ReadFile(srcPath)
	if err != nil || len(data) == 0 {
		return err
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(c.dir, "tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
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
		_ = os.Remove(final)
		if err2 := os.Rename(tmpName, final); err2 != nil {
			os.Remove(tmpName)
			return err2
		}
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
	if cache.Get(key, outPath) {
		return nil
	}
	if err := compileC(csrc, outPath, shared); err != nil {
		return err
	}
	_ = cache.Put(key, outPath)
	return nil
}
