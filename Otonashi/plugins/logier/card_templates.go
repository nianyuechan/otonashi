package logier

// card_templates.go parses each fixed card template once per process and shares
// the immutable result with every plugin instance. The help card is a 3.1 MB
// document with inline assets; re-parsing it for every page and every account
// was pure repeated work. ParseHTMLTemplate keeps the same contextual escaping
// and "missingkey=error" contract as the one-shot helper, and Execute is safe
// for concurrent use because each call owns its buffer.

import (
	"fmt"
	"sync"

	"github.com/nianyuechan/otonashi/Otonashi/pkg/plugin/sdk"
)

// mustParseCardTemplate parses a compile-time constant template at first use.
// A malformed constant is a programming error; tests parse every card template
// before release, so failing loudly here is better than rendering a broken card.
func mustParseCardTemplate(name, text string) *sdk.HTMLTemplate {
	parsed, err := sdk.ParseHTMLTemplate(name, text)
	if err != nil {
		panic(fmt.Sprintf("logier: %v", err))
	}
	return parsed
}

var (
	signCardHTML = sync.OnceValue(func() *sdk.HTMLTemplate {
		return mustParseCardTemplate("logier.sign.card", signCardTemplate)
	})
	fortuneCardHTML = sync.OnceValue(func() *sdk.HTMLTemplate {
		return mustParseCardTemplate("logier.jrys.card", fortuneCardTemplate)
	})
	marryCardHTML = sync.OnceValue(func() *sdk.HTMLTemplate {
		return mustParseCardTemplate("logier.marry.card", marryCardTemplate)
	})
	suanGuaCardHTML = sync.OnceValue(func() *sdk.HTMLTemplate {
		return mustParseCardTemplate("logier.suangua.card", suanGuaCardTemplate)
	})
	tarotCardHTML = sync.OnceValue(func() *sdk.HTMLTemplate {
		return mustParseCardTemplate("logier.tarot.card", tarotCardTemplate)
	})
	cpCardHTML = sync.OnceValue(func() *sdk.HTMLTemplate {
		return mustParseCardTemplate("logier.cpmaker.card", cpCardTemplate)
	})
	helpCardHTML = sync.OnceValue(func() *sdk.HTMLTemplate {
		return mustParseCardTemplate("logier.help.card", helpTemplate)
	})
)
