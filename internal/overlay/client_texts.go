package overlay

// server/client_texts.json as seen by the admin (extension X13: docs/intended-deviations.md,
// batch B3): the official texts of a language (French), key by key, that the server places
// as the seventh column of the client's dictionaries. The server reads the file at startup
// (forge.LoadClientTextsAtBoot); the dry-run verdict is that of its reader
// (forge.ValidateClientTexts), on F_RESOURCE_MST and the content's dictionaries, with
// BF_LANGUAGES: it does not depend on what is in service.

import (
	"strings"
	"sync"
	"time"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

// PathClientTexts: the file of the client's texts per language; KindClientTexts: its kind.
const (
	PathClientTexts = forge.PathClientTexts
	KindClientTexts = "client_texts"
)

// clientTextsMemo holds the latest dry-run verdict. Validating decodes the client's 103
// dictionaries (a few seconds): the same bytes, validated against the same roots and the same
// languages, keep their verdict for thirty seconds, the time of a sequence of pages.
var clientTextsMemo struct {
	sync.Mutex
	key string
	at  time.Time
	v   forge.ClientTextsVerdict
}

const clientTextsMemoFor = 30 * time.Second

// clientTextsVerdict returns the startup's verdict on these bytes.
func (e *env) clientTextsVerdict(data []byte) Verdict {
	src := forge.ClientTextsSource{MstRoot: e.s.cfg.MstRoot, AssetRoots: forge.ClientAssetRoots(), BalanceRoot: e.s.cfg.Root,
		Languages: forge.ClientLanguages()}
	key := forge.Sha256Hex(data) + "\x00" + src.MstRoot + "\x00" + src.BalanceRoot + "\x00" +
		strings.Join(src.AssetRoots, "\x00") + "\x00" + strings.Join(src.Languages, ",")
	// Like clientUnitsVerdict: the whole overlay, and the end of the memo (listcache.go).
	e.all = true
	clientTextsMemo.Lock()
	v, at := clientTextsMemo.v, clientTextsMemo.at
	fresh := clientTextsMemo.key == key && time.Since(at) < clientTextsMemoFor
	clientTextsMemo.Unlock()
	if fresh {
		e.boundedBy(at.Add(clientTextsMemoFor))
	} else {
		v = forge.ValidateClientTexts(data, src)
		clientTextsMemo.Lock()
		clientTextsMemo.key, clientTextsMemo.at, clientTextsMemo.v = key, time.Now(), v
		clientTextsMemo.Unlock()
	}
	if v.Error != "" {
		return refused(v.Error)
	}
	dict := func(n int) i18n.Msg {
		return pluralMsg(n, tr.M("%d dictionary", n), tr.M("%d dictionaries", n))
	}
	return accepted(tr.M("%s (%s) in %s; %s published with the column \"%s\" (%s), %s v%d",
		pluralMsg(v.Texts, tr.M("%d text", v.Texts), tr.M("%d texts", v.Texts)),
		pluralMsg(v.Lines, tr.M("%d line", v.Lines), tr.M("%d lines", v.Lines)),
		dict(v.Touched), dict(v.Published), v.Language, columnLabel(v.Language),
		v.Resource.ID, v.Resource.Version))
}

// columnLabel returns the column of a language, in plain words.
func columnLabel(language string) i18n.Msg {
	if language == "fr" {
		return tr.N("seventh value, patched client --language")
	}
	return tr.N("column of the language")
}
