package pluginkit

// This package is the public companion toolkit for business plugins. Its
// stability levels use the same type as the public SDK so documentation and
// tooling never have to translate between two enum sets.

import "github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"

// Stability is the stability level declared by the public SDK. It is an alias,
// not a second enum: a pluginkit level can be compared directly with sdk levels.
type Stability = sdk.Stability

// stabilityIndex is the single source of truth for what a plugin may rely on.
// Every exported top-level symbol in this package must appear here; the
// contract test in stability_test.go reads the package AST and fails otherwise.
var stabilityIndex = map[string]Stability{
	// Text command helpers.
	"CommandText": sdk.StabilityExperimental,
	"ReplyText":   sdk.StabilityExperimental,

	// Shared QQ avatar fetching and caching.
	"QQAvatarPrimarySize":              sdk.StabilityStable,
	"QQAvatarFallbackSize":             sdk.StabilityStable,
	"QQAvatarOutputSize":               sdk.StabilityStable,
	"QQAvatarCacheTTL":                 sdk.StabilityStable,
	"QQAvatarEndpoint":                 sdk.StabilityStable,
	"AvatarFetcher":                    sdk.StabilityStable,
	"NewAvatarFetcher":                 sdk.StabilityStable,
	"FetchQQAvatarDataURI":             sdk.StabilityStable,
	"GroupAvatarCachePrefix":           sdk.StabilityStable,
	"GroupAvatarEndpoint":              sdk.StabilityStable,
	"NewGroupAvatarFetcher":            sdk.StabilityStable,
	"FetchGroupAvatarDataURI":          sdk.StabilityStable,
	"FetchGroupAvatarDataURIWithStore": sdk.StabilityStable,
	"FetchQQAvatarDataURIWithStore":    sdk.StabilityStable,

	// Card rendering and bounded image payloads.
	"MaxCardBytes":                sdk.StabilityStable,
	"DefaultCardWidth":            sdk.StabilityStable,
	"PosterGlassWidth":            sdk.StabilityStable,
	"DefaultCardHeight":           sdk.StabilityStable,
	"CardOptions":                 sdk.StabilityStable,
	"CardRenderer":                sdk.StabilityStable,
	"CardResult":                  sdk.StabilityStable,
	"NewCardRenderer":             sdk.StabilityStable,
	"NewCardRendererFromTemplate": sdk.StabilityStable,
	"CompressCard":                sdk.StabilityStable,
	"CompressCardTo":              sdk.StabilityStable,
	"DecodeCardBytes":             sdk.StabilityStable,

	// Bounded QQ/OneBot json share-card URL extraction.
	"CardURLCandidate":        sdk.StabilityStable,
	"ExtractJSONCardURLs":     sdk.StabilityStable,
	"ExtractCardURLsFromData": sdk.StabilityStable,

	// Pooled HTTP client.
	"DefaultMaxRedirects": sdk.StabilityStable,
	"DefaultHTTPTimeout":  sdk.StabilityStable,
	"HTTPClient":          sdk.StabilityStable,
	"NewHTTPClient":       sdk.StabilityStable,
	"RedirectPolicy":      sdk.StabilityStable,

	// Cover and image data URI helpers.
	"DefaultCoverMaxWidth": sdk.StabilityStable,
	"MaxCoverInputBytes":   sdk.StabilityStable,
	"MaxCoverOutputBytes":  sdk.StabilityStable,
	"CoverDataURI":         sdk.StabilityStable,
	"ImageDataURI":         sdk.StabilityStable,

	// KV-backed single-flight loader.
	"Loader":    sdk.StabilityStable,
	"NewLoader": sdk.StabilityStable,

	// Finished help-card PNG cache.
	"CardPNGCache":    sdk.StabilityStable,
	"NewCardPNGCache": sdk.StabilityStable,
	"CardPNGKey":      sdk.StabilityStable,

	// Time-slot single-flight cache.
	"SlotCache":    sdk.StabilityExperimental,
	"NewSlotCache": sdk.StabilityExperimental,

	// Generic bounded TTL + LRU cache.
	"TTLLRUCache":       sdk.StabilityExperimental,
	"TTLLRUCacheConfig": sdk.StabilityExperimental,
	"NewTTLLRUCache":    sdk.StabilityExperimental,
	"CacheStats":        sdk.StabilityExperimental,

	// Shared glass help templates and validated inline backdrops.
	"PosterBackgroundCSS":   sdk.StabilityExperimental,
	"PosterCommandHelpHTML": sdk.StabilityExperimental,
	"GlassHelpHTML":         sdk.StabilityExperimental,

	// Shared rconsole media-card shell, footer and motif fragments.
	"MediaCardBaseCSS":   sdk.StabilityExperimental,
	"MediaCardFooterCSS": sdk.StabilityExperimental,
	"MediaCardMotifSVG":  sdk.StabilityExperimental,

	// Shared card themes and CSS fragments.
	"CardTheme":          sdk.StabilityStable,
	"ThemeMediaLight":    sdk.StabilityStable,
	"ThemeWarmLight":     sdk.StabilityStable,
	"ThemeMysticDark":    sdk.StabilityStable,
	"ThemeFreshLight":    sdk.StabilityStable,
	"CardThemeClass":     sdk.StabilityStable,
	"CardDesignCSS":      sdk.StabilityStable,
	"CardBaseCSS":        sdk.StabilityStable,
	"CardComponentsCSS":  sdk.StabilityStable,
	"BrandWatermarkCSS":  sdk.StabilityStable,
	"CoverScrimCSS":      sdk.StabilityStable,
	"BrandWatermarkHTML": sdk.StabilityStable,
	"JournalCornersHTML": sdk.StabilityStable,
	"PosterGlassCSS":     sdk.StabilityStable,

	// Shared original-image receipts and command arbitration.
	"OriginCommandText":       sdk.StabilityStable,
	"OriginPattern":           sdk.StabilityStable,
	"OriginNoReplyText":       sdk.StabilityStable,
	"OriginEmptyText":         sdk.StabilityStable,
	"OriginMissingText":       sdk.StabilityStable,
	"OriginMessageTTL":        sdk.StabilityStable,
	"OriginImageTTL":          sdk.StabilityStable,
	"OriginMessageRecord":     sdk.StabilityStable,
	"OriginLookupState":       sdk.StabilityStable,
	"OriginMissing":           sdk.StabilityStable,
	"OriginFound":             sdk.StabilityStable,
	"OriginEmpty":             sdk.StabilityStable,
	"OriginMessageKey":        sdk.StabilityStable,
	"OriginImageKey":          sdk.StabilityStable,
	"StoreCardOrigin":         sdk.StabilityStable,
	"LoadOrigin":              sdk.StabilityStable,
	"HandleCardOriginCommand": sdk.StabilityStable,

	// Shared Miyoushe/Miyoushe-adjacent transport policy and media helpers.
	"MiyousheAPIBaseDefault":    sdk.StabilityExperimental,
	"MiyousheAPITimeout":        sdk.StabilityExperimental,
	"MiyousheAPIResponseLimit":  sdk.StabilityExperimental,
	"MiyousheImageLimit":        sdk.StabilityExperimental,
	"MiyousheVideoLimit":        sdk.StabilityExperimental,
	"MiyousheRedirectLimit":     sdk.StabilityExperimental,
	"MiyousheRequestTimeout":    sdk.StabilityExperimental,
	"MiyousheMaxURLLength":      sdk.StabilityExperimental,
	"MiyousheDSSalt":            sdk.StabilityExperimental,
	"MiyousheUserAgent":         sdk.StabilityExperimental,
	"MiyousheReferer":           sdk.StabilityExperimental,
	"ErrMiyousheUpstream":       sdk.StabilityExperimental,
	"ErrMiyousheImageTooBig":    sdk.StabilityExperimental,
	"IsMiyousheOfficialHost":    sdk.StabilityExperimental,
	"IsMiyousheImageHost":       sdk.StabilityExperimental,
	"IsMiyousheVideoHost":       sdk.StabilityExperimental,
	"MiyousheRedirectAllowed":   sdk.StabilityExperimental,
	"MiyousheCheckRedirect":     sdk.StabilityExperimental,
	"NormalizeMiyousheMediaURL": sdk.StabilityExperimental,
	"NormalizeMiyousheVideoURL": sdk.StabilityExperimental,
	"MiyoushePublicIP":          sdk.StabilityExperimental,
	"NewMiyousheHTTPClient":     sdk.StabilityExperimental,
	"MiyousheDS":                sdk.StabilityExperimental,
	"SetMiyousheHeaders":        sdk.StabilityExperimental,
	"CleanMiyousheText":         sdk.StabilityExperimental,
	"DownloadMiyousheImage":     sdk.StabilityExperimental,
	"MiyousheGalleryOptions":    sdk.StabilityExperimental,
	"BuildMiyousheGalleryNodes": sdk.StabilityExperimental,

	// This classification surface.
	"Stability":   sdk.StabilityStable,
	"StabilityOf": sdk.StabilityStable,
}

// StabilityOf reports the declared level of an exported pluginkit symbol. The
// second result is false when the name is not part of this package's contract
// table.
func StabilityOf(name string) (Stability, bool) {
	level, ok := stabilityIndex[name]
	return level, ok
}
