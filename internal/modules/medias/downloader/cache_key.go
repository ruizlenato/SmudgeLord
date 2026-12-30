package downloader

import (
	"net/url"
	"regexp"
	"strings"
)

type MediaCacheService string

const (
	CacheBluesky     MediaCacheService = "bluesky"
	CacheFacebook    MediaCacheService = "facebook"
	CacheInstagram   MediaCacheService = "instagram"
	CachePinterest   MediaCacheService = "pinterest"
	CacheReddit      MediaCacheService = "reddit"
	CacheSubstack    MediaCacheService = "substack"
	CacheThreads     MediaCacheService = "threads"
	CacheTikTok      MediaCacheService = "tiktok"
	CacheTwitter     MediaCacheService = "twitter"
	CacheXiaohongshu MediaCacheService = "xiaohongshu"
	CacheYouTube     MediaCacheService = "youtube"
)

type MediaCacheKey struct {
	service MediaCacheService
	postID  string
	scope   string
}

func NewMediaCacheKey(service MediaCacheService, postID string) MediaCacheKey {
	return MediaCacheKey{service: service, postID: postID}
}

func BlueskyMediaCacheKey(author, postID string) MediaCacheKey {
	if !strings.HasPrefix(author, "did:") {
		author = strings.ToLower(author)
	}
	return MediaCacheKey{service: CacheBluesky, postID: postID, scope: author}
}

func FacebookMediaCacheKey(kind, postID string) MediaCacheKey {
	return MediaCacheKey{service: CacheFacebook, postID: postID, scope: kind}
}

func TwitterMediaCacheKey(postID string, options Options) MediaCacheKey {
	variant := "normal"
	switch {
	case options.ForceBigVideos:
		variant = "large"
	case options.ForceSmallVideos:
		variant = "small"
	}
	return MediaCacheKey{service: CacheTwitter, postID: postID, scope: variant}
}

func (key MediaCacheKey) storageKey() string {
	if key.service == "" || key.postID == "" || (key.scope == "" && (key.service == CacheBluesky || key.service == CacheTwitter)) {
		return ""
	}
	return "media-cache:v2:" + url.QueryEscape(string(key.service)) + ":" + url.QueryEscape(key.scope) + ":" + url.QueryEscape(key.postID)
}

var (
	legacySubstackID = regexp.MustCompile(`^substack:[0-9]+$`)
	legacyRedditID   = regexp.MustCompile(`^[A-Za-z0-9_]+/[A-Za-z0-9]+$`)
)

func (key MediaCacheKey) legacyStorageKey() string {
	switch key.service {
	case CacheSubstack:
		if legacySubstackID.MatchString(key.postID) {
			return "media-cache:" + key.postID
		}
	case CacheReddit:
		if legacyRedditID.MatchString(key.postID) {
			return "media-cache:" + key.postID
		}
	}
	return ""
}

func (key MediaCacheKey) Bind(post PostInfo) PostInfo {
	if post.ID == key.postID {
		post.mediaCacheKey = key.storageKey()
	}
	return post
}
