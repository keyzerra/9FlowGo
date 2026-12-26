// Port of 9router open-sse/services/browserProfileCache.js.
package weblogin

import (
	"fmt"
	"os"
	"path/filepath"
)

var cacheDirs = []string{
	"Default/Cache",
	"Default/Code Cache",
	"Default/GPUCache",
	"Default/DawnWebGPUCache",
	"Default/DawnGraphiteCache",
	"Default/GrShaderCache",
	"Default/ShaderCache",
	"Default/Service Worker/CacheStorage",
	"Default/Service Worker/ScriptCache",
	"GraphiteDawnCache",
}

func directorySize(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		full := filepath.Join(dir, entry.Name())
		if entry.IsDir() {
			total += directorySize(full)
			continue
		}
		if info, err := entry.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// PruneResult mirrors {freedBytes, removed}.
type PruneResult struct {
	FreedBytes int64
	Removed    []string
}

// PruneProfileCaches mirrors pruneProfileCaches.
func PruneProfileCaches(profileDir string) PruneResult {
	res := PruneResult{}
	for _, rel := range cacheDirs {
		target := filepath.Join(profileDir, rel)
		if _, err := os.Stat(target); err != nil {
			continue
		}
		before := directorySize(target)
		if err := os.RemoveAll(target); err != nil {
			continue
		}
		res.Removed = append(res.Removed, rel)
		res.FreedBytes += before
	}
	return res
}

// FormatBytes mirrors formatBytes.
func FormatBytes(bytes int64) string {
	if bytes == 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB"}
	value := float64(bytes)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if value >= 10 || unit == 0 {
		return fmt.Sprintf("%.0f %s", value, units[unit])
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
