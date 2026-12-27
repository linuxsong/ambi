//go:build !js

package text

const (
	layoutCacheBytes     = 32 << 20 // 32 MiB resident budget for layouts
	layoutCacheBytesHard = 64 << 20 // 64 MiB frame hard ceiling
	layoutCacheMaxEntry  = 32 << 20 // skip global cache for giant paragraphs
	shapeCacheBytes      = 32 << 20 // 32 MiB resident budget for shapes
	shapeCacheBytesHard  = 64 << 20 // 64 MiB frame hard ceiling
	shapeCacheMaxEntry   = 32 << 20 // skip global cache for giant inputs
)
