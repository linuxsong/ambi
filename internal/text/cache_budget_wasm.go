//go:build js

package text

const (
	layoutCacheBytes     = 8 << 20  // 8 MiB resident budget for layouts on js/wasm
	layoutCacheBytesHard = 16 << 20 // 16 MiB frame hard ceiling on js/wasm
	layoutCacheMaxEntry  = 8 << 20  // skip global cache for giant paragraphs on js/wasm
	shapeCacheBytes      = 8 << 20  // 8 MiB resident budget for shapes on js/wasm
	shapeCacheBytesHard  = 16 << 20 // 16 MiB frame hard ceiling on js/wasm
	shapeCacheMaxEntry   = 8 << 20  // skip global cache for giant inputs on js/wasm
)
