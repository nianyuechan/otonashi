package app

import (
	"context"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
	"github.com/nianyuechan/otonashi/Otonashi/plugins/logier"
)

// CardBackground is the shared illustration payload consumed by card plugins:
// the inline data URI plus the normalized unscaled original kept for the shared
// #查看原图 receipt. Original is nil when normalization failed or produced no
// bytes; URI may still be non-empty in that case.
type CardBackground struct {
	URI          string
	Original     []byte
	OriginalMIME string
}

// ResolveCardBackground resolves kind's shared illustration for one card
// request and normalizes its original bytes. A nil provider, provider error or
// empty picture returns the zero value. An original normalization failure or
// empty normalized original keeps the inline URI and leaves Original and
// OriginalMIME empty.
func ResolveCardBackground(ctx context.Context, provider logier.IllustrationProvider, kind string, accountID, groupID, userID int64, store sdk.KVStore) CardBackground {
	if provider == nil {
		return CardBackground{}
	}
	picture, err := provider.Illustration(ctx, logier.IllustrationRequest{
		Kind:      kind,
		AccountID: accountID,
		GroupID:   groupID,
		UserID:    userID,
		Store:     store,
	})
	if err != nil || len(picture.Data) == 0 {
		return CardBackground{}
	}
	background := CardBackground{URI: picture.DataURI()}
	original, mime := picture.OriginalImage()
	original, mime, err = logier.IllustrationOriginalBytes(logier.Illustration{Data: original, MIME: mime})
	if err != nil || len(original) == 0 {
		return background
	}
	background.Original = original
	background.OriginalMIME = mime
	return background
}
