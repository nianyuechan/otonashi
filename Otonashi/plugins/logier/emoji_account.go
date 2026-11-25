package logier

// This file is the option-layer seam that lets one deployment serve several bot
// accounts from different offline libraries. It deliberately stays a narrow
// read-only function instead of a resource manager: the application builds one
// startup table, and every slice resolves one provider per accepted event.

// EmojiProviderForAccount is the optional, read-only account selector at the
// logier option layer. A nil selector keeps the legacy single-provider wiring;
// a non-nil selector is authoritative for every event.
//
// The function is called once for each accepted event with the bot account
// (Event.SelfID) and must be safe for concurrent use. It must return an untyped
// nil interface value when that account deliberately has no material: nil means
// "this account has no material", and the slice then answers with its
// account-scoped text instead of falling back to the legacy provider, a
// constructor placeholder or another account's library. A typed nil pointer
// would defeat that check and leave a provider that panics when used, so a
// selector must not return one.
type EmojiProviderForAccount func(accountID int64) EmojiProvider

// emojiSelection is the per-plugin provider resolver. When selector is nil the
// legacy behaviour is unchanged: every event uses legacy, which the constructor
// has already defaulted to the poke placeholder or the explicit no-material
// provider. When selector is non-nil its per-event answer is authoritative,
// including "no material".
type emojiSelection struct {
	selector EmojiProviderForAccount
	legacy   EmojiProvider
}

// selectForAccount resolves the provider exactly once for one accepted event.
// hasMaterial false means the account has no material at all: the caller must
// answer with its account-scoped text and must not call any provider. The
// returned provider is a local value; nothing is stored on the plugin, so two
// accounts handled by the same plugin instance never share a selection.
func (s emojiSelection) selectForAccount(accountID int64) (EmojiProvider, bool) {
	if s.selector == nil {
		return s.legacy, s.legacy != nil
	}
	provider := s.selector(accountID)
	return provider, provider != nil
}
