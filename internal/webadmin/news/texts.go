package news

// The texts of the web pages (plan § 4.12): table web_content (a key, a language, a title,
// a body in restricted Markdown or a simple value), default texts embedded in English and
// in French, "web_content" section of the full import and export. The in-game pages (batch
// W11) and the public site (batch W12) read them through Texts.Get.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"bfserver/internal/audit"
	"bfserver/internal/db"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// RecordsSection is the section of the import and export envelope.
const RecordsSection = "web_content"

// Kinds of values.
const (
	KindMarkdown = "markdown" // title and body in restricted Markdown
	KindLine     = "line"     // a line of text
	KindURL      = "url"      // an http(s) address, or empty
	KindBool     = "bool"     // "true" or "false"
	KindUnits    = "units"    // a list of unit ids, separated by spaces, commas or semicolons
)

// Langs are the languages of the texts (the first is the fallback one).
var Langs = []string{"en", "fr"}

// TextKey is a text key; its group, label and help are messages, put in the reader's
// language by whoever shows them.
type TextKey struct {
	Key   string
	Group i18n.Msg
	Label i18n.Msg
	Kind  string
	Help  i18n.Msg
	Free  bool // free page /p/<slug>
	// Max is the most characters of a KindLine value (0: maxLine).
	Max int
}

// maxLine is the most characters of a line of text.
const maxLine = 300

// MaxLen returns the most characters of a KindLine value.
func (k TextKey) MaxLen() int {
	if k.Max > 0 {
		return k.Max
	}
	return maxLine
}

var textKeys = []TextKey{
	{Key: "site.name", Group: grpSite, Label: tr.N("Server name"), Kind: KindLine, Max: 40, Help: tr.N("At the top of the public site and of the in-game pages. 40 characters at most: it must fit in the header of a phone.")},
	{Key: "site.tagline", Group: grpSite, Label: tr.N("Tagline"), Kind: KindLine, Help: tr.N("Under the name, on the home page of the public site.")},
	{Key: "site.discord_url", Group: grpSite, Label: tr.N("Discord link"), Kind: KindURL, Help: tr.N("\"Join\" button of the home page and contact page; empty: no button.")},
	{Key: "site.source_url", Group: grpSite, Label: tr.N("Source code (AGPL § 13)"), Kind: KindURL, Help: tr.N("Link to the source code of the server, in the footer everywhere.")},
	{Key: "site.indexing", Group: grpSite, Label: tr.N("Indexing by search engines"), Kind: KindBool, Help: tr.N("\"true\": the public site lets itself be indexed (otherwise noindex).")},
	{Key: "home.hero", Group: grpHome, Label: tr.N("Hero"), Kind: KindMarkdown, Help: tr.N("Title and text at the top of the home page of the public site.")},
	{Key: "home.party", Group: grpHome, Label: tr.N("Party of the home page"), Kind: KindUnits, Help: tr.N("Unit numbers separated by spaces, commas or semicolons, six at most. The home page leaves out a number the catalog does not know and a unit without a battle sprite or a Brave Burst; with fewer than three units left, or an empty value, it shows no party.")},
	{Key: "home.howto", Group: grpHome, Label: tr.N("How to play"), Kind: KindMarkdown, Help: tr.N("The steps to join the server (numbered list).")},
	{Key: "page.terms", Group: grpPages, Label: tr.N("Terms of use"), Kind: KindMarkdown, Help: tr.N("terms.htm page of the game (and the acceptance box of the first launch). The AGPL notice of the C++ server stays shown under this text.")},
	{Key: "page.credits", Group: grpPages, Label: tr.N("Credits"), Kind: KindMarkdown, Help: tr.N("Menu › Credits of the game.")},
	{Key: "page.contact", Group: grpPages, Label: tr.N("Contact"), Kind: KindMarkdown, Help: tr.N("Help › Contact Us of the game (target of contact_url).")},
	{Key: "page.friend", Group: grpPages, Label: tr.N("Referral"), Kind: KindMarkdown, Help: tr.N("friend.php page (browser, Friend ID of the player).")},
	{Key: "page.guide", Group: grpPages, Label: tr.N("Install guide"), Kind: KindMarkdown, Help: tr.N("/p/guide page of the public site, where \"Start playing\" and \"How to play\" lead. Step 1 should say where players get the patched app: put the link to it there.")},
	{Key: "page.transfer", Group: grpPages, Label: tr.N("Account transfer"), Kind: KindMarkdown, Help: tr.N("Free page /p/transfer, target of transfer_site_url.")},
	{Key: "page.slots", Group: grpPages, Label: tr.N("Brave Slots help"), Kind: KindMarkdown, Help: tr.N("Help of the slot machine (the prize table comes from brave_slots.json).")},
	{Key: "footer.disclaimer", Group: tr.N("Footer"), Label: tr.N("\"Not affiliated\" disclaimer"), Kind: KindLine, Help: tr.N("In the footer of the public site and of the in-game pages.")},
	// Bounties of the public site (docs/web/public-site.md): the two switches (value of the
	// site's default language, like site.indexing) and the texts of the page.
	{Key: "bounty.enabled", Group: grpBounties, Label: tr.N("\"Bounties\" page"), Kind: KindBool, Help: tr.N("\"true\": the public site serves the /bounty page and lists it in its navigation; \"false\": the page does not exist.")},
	{Key: "bounty.auto", Group: grpBounties, Label: tr.N("Automatic section of the bounties"), Kind: KindBool, Help: tr.N("\"true\": the /bounty page also shows what the server itself knows of its gaps (files requested and missing, missions without a battle, units without an image).")},
	{Key: "bounty.intro", Group: grpBounties, Label: tr.N("Introduction of the bounties"), Kind: KindMarkdown, Help: tr.N("Title and text at the top of the /bounty page of the public site.")},
	{Key: "bounty.howto", Group: grpBounties, Label: tr.N("How to send"), Kind: KindMarkdown, Help: tr.N("\"How to send\" section of the /bounty page. The site takes no file: this text says whom to write to. The Discord button is added to it when the Discord link is filled in.")},
	{Key: "bounty.have", Group: grpBounties, Label: tr.N("We already have"), Kind: KindMarkdown, Help: tr.N("\"We already have\" section of the /bounty page: what there is no point in sending.")},
}

// Groups of the text keys.
var (
	grpSite     = tr.N("Site")
	grpHome     = tr.N("Home")
	grpPages    = tr.N("Pages")
	grpBounties = tr.N("Bounties")
	grpFree     = tr.N("Free pages")
)

// defaults: [key][language] = {title, body}.
var defaults = map[string]map[string][2]string{
	"site.name":         {"en": {"", "Brave Frontier private server"}, "fr": {"", "Serveur privé Brave Frontier"}},
	"site.tagline":      {"en": {"", "A fan server for the Global client: the game, its gates and its events, alive again."}, "fr": {"", "Un serveur de fans pour le client Global : le jeu, ses portails et ses événements, de nouveau vivants."}},
	"site.discord_url":  {"en": {"", ""}, "fr": {"", ""}},
	"site.source_url":   {"en": {"", ""}, "fr": {"", ""}},
	"site.indexing":     {"en": {"", "false"}, "fr": {"", "false"}},
	"home.hero":         {"en": {"Summoners, Grand Gaia awaits", "The towers of Grand Gaia are open again. Install the patched app, create your account and play, or bring back the account you already have."}, "fr": {"Invocateurs, Grand Gaia vous attend", "Les tours de Grand Gaia sont de nouveau ouvertes. Installez l'application modifiée, créez votre compte et jouez, ou reprenez celui que vous avez déjà."}},
	"home.party":        {"en": {"", web.DefaultParty}, "fr": {"", web.DefaultParty}},
	"home.howto":        {"en": {"How to play", "1. Install the patched app: the [install guide](/p/guide) says where to get it.\n2. Start the game and create your account.\n3. Coming from another device? Bring your account back with Menu › Account."}, "fr": {"Comment jouer", "1. Installez l'application modifiée : le [guide d'installation](/p/guide) dit où la trouver.\n2. Lancez le jeu et créez votre compte.\n3. Vous venez d'un autre appareil ? Reprenez votre compte avec Menu › Account."}},
	"page.guide":        {"en": {"Install guide", "This server runs the Global version of Brave Frontier. You play with a patched app that connects to it.\n\n1. Get the patched app from the team that runs this server: ask for it where they announce the server (their Discord, forum or website).\n2. On Android, allow the installation of apps from this source, then install it.\n3. Start the game: it downloads its data from this server.\n4. Create your account. To keep it, choose a username and a password in Menu › Account.\n\nAlready playing on another device? See [Account transfer](/p/transfer)."}, "fr": {"Guide d'installation", "Ce serveur fait tourner la version Global de Brave Frontier. On y joue avec une application modifiée qui se connecte à lui.\n\n1. Procurez-vous l'application modifiée auprès de l'équipe du serveur : demandez-la là où elle annonce le serveur (son Discord, son forum ou son site).\n2. Sur Android, autorisez l'installation d'applications depuis cette source, puis installez-la.\n3. Lancez le jeu : il télécharge ses données depuis ce serveur.\n4. Créez votre compte. Pour le garder, choisissez un pseudo et un mot de passe dans Menu › Account.\n\nVous jouez déjà sur un autre appareil ? Voyez le [transfert de compte](/p/transfer)."}},
	"page.terms":        {"en": {"Terms of use", "This is a free, non-commercial fan server, not affiliated with gumi or Alim.\n\n- Play fair: no cheats, no exploits, no harassment.\n- An account that breaks these rules may be reset or removed.\n- The service comes with no warranty and may stop at any time."}, "fr": {"Conditions d'utilisation", "Ce serveur de fans est gratuit et non commercial, sans lien avec gumi ni Alim.\n\n- Jouez loyalement : ni triche, ni exploitation de failles, ni harcèlement.\n- Un compte qui enfreint ces règles peut être remis à zéro ou supprimé.\n- Le service est fourni sans garantie et peut s'arrêter à tout moment."}},
	"page.credits":      {"en": {"Credits", "Brave Frontier © gumi Inc. and © Alim Co., Ltd. Game art and texts belong to their owners.\n\nServer: decompfrontier, joppe2001 and bf-private-server, and this project. Fonts under the SIL Open Font License."}, "fr": {"Crédits", "Brave Frontier © gumi Inc. et © Alim Co., Ltd. Les images et les textes du jeu appartiennent à leurs ayants droit.\n\nServeur : decompfrontier, joppe2001 et bf-private-server, et ce projet. Polices sous licence SIL Open Font License."}},
	"page.contact":      {"en": {"Contact", "Reach the team on our Discord. Give your Friend ID: it helps us find your account."}, "fr": {"Contact", "Écrivez à l'équipe sur notre Discord. Donnez votre Friend ID : il nous aide à retrouver votre compte."}},
	"page.friend":       {"en": {"Invite a friend", "Share your Friend ID. Your friend adds you from Social › Add Friend."}, "fr": {"Inviter un ami", "Partagez votre Friend ID. Votre ami vous ajoute depuis Social › Add Friend."}},
	"page.transfer":     {"en": {"Account transfer", "Moving to a new device? Choose a username and a password in Menu › Account, then sign in with them on the new device."}, "fr": {"Transfert de compte", "Vous changez d'appareil ? Choisissez un pseudo et un mot de passe dans Menu › Account, puis connectez-vous avec sur le nouvel appareil."}},
	"page.slots":        {"en": {"Brave Slots", "Line up the symbols of a row to win the prize shown for it. Prizes go to your gift box."}, "fr": {"Brave Slots", "Alignez les symboles d'une ligne pour gagner le lot indiqué. Les lots arrivent dans votre boîte de cadeaux."}},
	"footer.disclaimer": {"en": {"", "Unofficial fan server, not affiliated with gumi or Alim. Brave Frontier is a trademark of its owners."}, "fr": {"", "Serveur de fans non officiel, sans lien avec gumi ni Alim. Brave Frontier est une marque de ses ayants droit."}},
	"bounty.enabled":    {"en": {"", "false"}, "fr": {"", "false"}},
	"bounty.auto":       {"en": {"", "false"}, "fr": {"", "false"}},
	"bounty.intro": {
		"en": {"Bounty hunting", "This server brings back a game whose data was never saved in full. Here is what is still missing. If you kept old captures, files or screenshots, they may be exactly what we are looking for."},
		"fr": {"Avis de recherche", "Ce serveur fait revivre un jeu dont les données n'ont jamais été sauvegardées en entier. Voici ce qui manque encore. Si vous avez gardé d'anciennes captures, des fichiers ou des images d'écran, c'est peut-être ce que nous cherchons."}},
	"bounty.howto": {
		"en": {"How to send", "This site takes no upload. Write to the team that runs this server and name the notice you can help with (its identifier, for example `COMBAT-1`).\n\n" +
			"**Good sources**\n\n" +
			"- network captures of the game, made while the official servers were running;\n" +
			"- files kept from an old installation: the data folder of the app, the backup of a phone or of an emulator;\n" +
			"- videos and screenshots where the numbers can be read;\n" +
			"- archived pages (wikis, forums, spreadsheets), with their address.\n\n" +
			"**Before you send**\n\n" +
			"- Say where the file comes from and when it was made: an original is worth more than an edited copy.\n" +
			"- Never send a file that holds a login: account identifier, password, token, session cookie. Remove them first, or ask us how.\n" +
			"- Send only what you are allowed to share."},
		"fr": {"Comment envoyer", "Ce site ne reçoit aucun fichier. Écrivez à l'équipe du serveur en citant l'avis concerné (son identifiant, par exemple `COMBAT-1`).\n\n" +
			"**Les bonnes sources**\n\n" +
			"- des captures réseau du jeu, faites quand les serveurs officiels tournaient ;\n" +
			"- des fichiers gardés d'une ancienne installation : le dossier de données de l'application, la sauvegarde d'un téléphone ou d'un émulateur ;\n" +
			"- des vidéos et des captures d'écran où les chiffres se lisent ;\n" +
			"- des pages archivées (wikis, forums, tableurs), avec leur adresse.\n\n" +
			"**Avant d'envoyer**\n\n" +
			"- Dites d'où vient le fichier et de quand il date : un original vaut mieux qu'une copie retouchée.\n" +
			"- N'envoyez jamais un fichier qui contient un identifiant de connexion : identifiant de compte, mot de passe, jeton, cookie de session. Retirez-les d'abord, ou demandez-nous comment faire.\n" +
			"- N'envoyez que ce que vous avez le droit de partager."}},
	"bounty.have": {
		"en": {"We already have", "No need to send these again:\n\n" +
			"- the last Global client (2.19.6) and the files it downloads;\n" +
			"- the tables of that client: units, skills, items, missions, gates;\n" +
			"- the mission archive of the community, where 192 missions kept their original battles of 2014;\n" +
			"- the public datamines of the game: unit, skill and item data, the enemy AI table of May 2017, the mission dumps of 2014."},
		"fr": {"Nous avons déjà", "Inutile de renvoyer :\n\n" +
			"- le dernier client Global (2.19.6) et les fichiers qu'il télécharge ;\n" +
			"- les tables de ce client : unités, compétences, objets, missions, portails ;\n" +
			"- l'archive des missions de la communauté, où 192 missions ont gardé leurs combats d'origine de 2014 ;\n" +
			"- les extractions publiques du jeu : données des unités, des compétences et des objets, table d'IA des ennemis de mai 2017, relevés de missions de 2014."}},
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// LookupText returns the definition of a key: the catalog, or a free page page.<slug>.
func LookupText(key string) (TextKey, bool) {
	for _, k := range textKeys {
		if k.Key == key {
			return k, true
		}
	}
	if slug, ok := strings.CutPrefix(key, "page."); ok && slugRe.MatchString(slug) {
		return TextKey{Key: key, Group: grpFree, Label: tr.M("Free page /p/%s", slug), Kind: KindMarkdown,
			Help: tr.M("Free page of the public site, /p/%s.", slug), Free: true}, true
	}
	return TextKey{}, false
}

func validLang(lang string) bool { return lang == "en" || lang == "fr" }

// DefaultText returns the default text (the English one if the language has none); false
// for a free page (no default text).
func DefaultText(key, lang string) (title, body string, ok bool) {
	d, ok := defaults[key]
	if !ok {
		return "", "", false
	}
	v, ok := d[lang]
	if !ok {
		v = d["en"]
	}
	return v[0], v[1], true
}

// Text is a text in service.
type Text struct {
	Key       string `json:"key"`
	Lang      string `json:"lang"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
	UpdatedBy int64  `json:"-"`
	Stored    bool   `json:"-"` // in the database (otherwise: default)
}

// Texts holds the page texts.
type Texts struct {
	db  *db.DB
	now func() time.Time
}

// NewTexts returns the texts of the database d (nil: default texts only).
func NewTexts(d *db.DB, now func() time.Time) *Texts {
	if now == nil {
		now = time.Now
	}
	return &Texts{db: d, now: now}
}

// Get returns the text (key, lang) in service: the database, otherwise the default text;
// false: unknown key, or missing free page.
func (t *Texts) Get(ctx context.Context, key, lang string) (Text, bool, error) {
	if _, ok := LookupText(key); !ok || !validLang(lang) {
		return Text{}, false, nil
	}
	if t != nil && t.db != nil {
		res, err := t.db.Exec(ctx, "SELECT title, body, updated_at, updated_by FROM web_content WHERE content_key = $1 AND lang = $2;", key, lang)
		if err != nil {
			return Text{}, false, err
		}
		if !res.Empty() {
			row := res.Front()
			return Text{Key: key, Lang: lang, Title: row.String("title"), Body: row.String("body"), UpdatedAt: row.Int64("updated_at"),
				UpdatedBy: row.Int64("updated_by"), Stored: true}, true, nil
		}
	}
	title, body, ok := DefaultText(key, lang)
	return Text{Key: key, Lang: lang, Title: title, Body: body}, ok, nil
}

// Stored returns the texts in the database, by key then language.
func (t *Texts) Stored(ctx context.Context) ([]Text, error) {
	if t == nil || t.db == nil {
		return nil, nil
	}
	return storedTexts(ctx, t.db)
}

func storedTexts(ctx context.Context, d db.Database) ([]Text, error) {
	res, err := d.Exec(ctx, "SELECT content_key, lang, title, body, updated_at, updated_by FROM web_content ORDER BY content_key, lang;")
	if err != nil {
		return nil, err
	}
	out := make([]Text, 0, res.Len())
	for _, row := range res.Rows() {
		out = append(out, Text{Key: row.String("content_key"), Lang: row.String("lang"), Title: row.String("title"), Body: row.String("body"),
			UpdatedAt: row.Int64("updated_at"), UpdatedBy: row.Int64("updated_by"), Stored: true})
	}
	return out, nil
}

// checkText: does the text respect the kind of its key? (the reason; a zero message: yes)
func checkText(k TextKey, title, body string) (field string, msg i18n.Msg) {
	switch k.Kind {
	case KindMarkdown:
		if utf8.RuneCountInString(title) > maxTitle {
			return "title", tr.M("The title exceeds %d characters.", maxTitle)
		}
		if len(body) > maxBody {
			return "body", tr.N("The text exceeds 64 KiB.")
		}
		if k.Free && strings.TrimSpace(body) == "" {
			return "body", tr.N("A free page needs a text.")
		}
	case KindLine:
		if strings.ContainsAny(body, "\r\n") || utf8.RuneCountInString(body) > k.MaxLen() {
			return "body", tr.M("A single line, %d characters at most.", k.MaxLen())
		}
		if strings.TrimSpace(body) == "" {
			return "body", tr.N("This text cannot be empty (restore the default value instead).")
		}
	case KindURL:
		if body != "" {
			if m := checkAbsolute(body, 512); !m.IsZero() {
				return "body", m
			}
		}
	case KindBool:
		if body != "true" && body != "false" {
			return "body", tr.N("\"true\" or \"false\".")
		}
	case KindUnits:
		if m := checkUnits(body); !m.IsZero() {
			return "body", m
		}
	}
	return "", i18n.Msg{}
}

// checkUnits checks a KindUnits list with the public site's rule (web.SplitUnitList): unit
// numbers (1 to 9 digits, no leading zero), web.MaxParty at most, each once (a zero message:
// valid).
func checkUnits(body string) i18n.Msg {
	ids := web.SplitUnitList(body)
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if _, ok := web.UnitID(id); !ok {
			return tr.M("\"%s\" is not a unit number.", id)
		}
		if seen[id] {
			return tr.M("Unit %s appears twice.", id)
		}
		seen[id] = true
	}
	if len(ids) > web.MaxParty {
		return tr.M("%d units at most.", web.MaxParty)
	}
	return i18n.Msg{}
}

// CheckText is the "Page texts" validation for another page that writes through Texts.Set
// ("Public site" page, the contenus command): does the text respect the kind of its key?
// field: "title" or "body"; msg: the reason, put in a language by the caller (a zero
// message: yes).
func CheckText(key, title, body string) (field string, msg i18n.Msg) {
	k, ok := LookupText(key)
	if !ok {
		return "body", tr.N("Unknown text.")
	}
	return checkText(k, title, body)
}

func upsertText(ctx context.Context, d db.Database, key, lang, title, body string, at, by int64) error {
	_, err := d.Exec(ctx, "INSERT INTO web_content(content_key, lang, title, body, updated_at, updated_by) VALUES($1, $2, $3, $4, $5, $6)"+
		" ON CONFLICT(content_key, lang) DO UPDATE SET title = excluded.title, body = excluded.body,"+
		" updated_at = excluded.updated_at, updated_by = excluded.updated_by;", key, lang, title, body, at, by)
	return err
}

// Set writes a text, audited in the same transaction.
func (t *Texts) Set(ctx context.Context, actor overlay.Actor, key, lang, title, body string) error {
	k, ok := LookupText(key)
	if !ok || !validLang(lang) {
		return fmt.Errorf("unknown text: %s (%s)", key, lang)
	}
	if k.Kind != KindMarkdown {
		title = ""
	}
	before, _, err := t.Get(ctx, key, lang)
	if err != nil {
		return err
	}
	return db.RunInTx(ctx, t.db, func(tx *db.Tx) error {
		if err := upsertText(ctx, tx, key, lang, title, body, t.now().Unix(), actor.ID); err != nil {
			return err
		}
		_, err := audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "texts.update", TargetKind: "text", TargetID: key + "/" + lang,
			Summary: i18n.Encode(tr.M("text %s (%s) changed", key, lang)), Before: map[string]any{"title": before.Title, "body": before.Body, "default": !before.Stored},
			After: map[string]any{"title": title, "body": body}}))
		return err
	})
}

// Reset restores the default text (the row leaves the database), audited.
func (t *Texts) Reset(ctx context.Context, actor overlay.Actor, key, lang string) error {
	before, ok, err := t.Get(ctx, key, lang)
	if err != nil || !ok || !before.Stored {
		return err
	}
	return db.RunInTx(ctx, t.db, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, "DELETE FROM web_content WHERE content_key = $1 AND lang = $2;", key, lang); err != nil {
			return err
		}
		_, err := audit.Write(ctx, tx, actor.AuditEntry(audit.Entry{Action: "texts.reset", TargetKind: "text", TargetID: key + "/" + lang,
			Summary: i18n.Encode(tr.M("text %s (%s) restored to its default value", key, lang)), Before: map[string]any{"title": before.Title, "body": before.Body}}))
		return err
	})
}

// recordText is an entry of the "web_content" section.
type recordText struct {
	Key       string `json:"key"`
	Lang      string `json:"lang"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

func decodeRecords(raw json.RawMessage) ([]recordText, error) {
	var out []recordText
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		return nil, tr.Errorf("the web_content section is a list of {key, lang, title, body}: %s", err)
	}
	seen := map[string]bool{}
	for i, r := range out {
		k, ok := LookupText(r.Key)
		if !ok {
			return nil, tr.Errorf("entry %d: unknown key %q", i+1, r.Key)
		}
		if !validLang(r.Lang) {
			return nil, tr.Errorf("entry %d (%s): language %q, en or fr expected", i+1, r.Key, r.Lang)
		}
		if seen[r.Key+"/"+r.Lang] {
			return nil, tr.Errorf("entry %d: %s (%s) is given twice", i+1, r.Key, r.Lang)
		}
		seen[r.Key+"/"+r.Lang] = true
		if _, msg := checkText(k, r.Title, r.Body); !msg.IsZero() {
			return nil, tr.Errorf("entry %d (%s, %s): %s", i+1, r.Key, r.Lang, msg)
		}
	}
	return out, nil
}

// Section returns the "web_content" section of the full import and export: the texts in
// the database (the default texts are not in it); an import writes or replaces those it
// gives and keeps the others.
func (t *Texts) Section() overlay.RecordSection {
	return overlay.RecordSection{
		Label: tr.N("Page texts"),
		Export: func(ctx context.Context, d db.Database) (json.RawMessage, error) {
			rows, err := storedTexts(ctx, d)
			if err != nil {
				return nil, err
			}
			out := make([]recordText, 0, len(rows))
			for _, r := range rows {
				out = append(out, recordText{Key: r.Key, Lang: r.Lang, Title: r.Title, Body: r.Body, UpdatedAt: r.UpdatedAt})
			}
			return json.Marshal(out)
		},
		Check: func(ctx context.Context, d db.Database, raw json.RawMessage) (i18n.Msg, error) {
			rows, err := decodeRecords(raw)
			if err != nil {
				return i18n.Msg{}, err
			}
			return tr.M("%d text(s) written or replaced; the other texts stay.", len(rows)), nil
		},
		Apply: func(ctx context.Context, tx *db.Tx, raw json.RawMessage) error {
			rows, err := decodeRecords(raw)
			if err != nil {
				return err
			}
			for _, r := range rows {
				title := r.Title
				if k, _ := LookupText(r.Key); k.Kind != KindMarkdown {
					title = ""
				}
				if err := upsertText(ctx, tx, r.Key, r.Lang, title, r.Body, t.now().Unix(), 0); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// ---- Pages -------------------------------------------------------------------------------

type textCell struct {
	Lang      string
	Stored    bool
	UpdatedAt int64
}

type textRow struct {
	TextKey
	Cells []textCell
}

type textGroup struct {
	Title i18n.Msg
	Rows  []textRow
}

type textsView struct {
	Tabs     []tab
	CanWrite bool
	Groups   []textGroup
	NoDB     bool
}

func (m *module) textsList(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	stored, err := m.texts.Stored(r.Context())
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	byKey := map[string]map[string]Text{}
	keys := append([]TextKey(nil), textKeys...)
	for _, s := range stored {
		if byKey[s.Key] == nil {
			byKey[s.Key] = map[string]Text{}
			if k, ok := LookupText(s.Key); ok && k.Free {
				keys = append(keys, k)
			}
		}
		byKey[s.Key][s.Lang] = s
	}
	v := textsView{Tabs: m.tabs(c, "/pages"), CanWrite: canWrite(c) && m.cfg.DB != nil, NoDB: m.cfg.DB == nil}
	index := map[string]int{}
	for _, k := range keys {
		row := textRow{TextKey: k}
		for _, lang := range Langs {
			s, ok := byKey[k.Key][lang]
			row.Cells = append(row.Cells, textCell{Lang: lang, Stored: ok, UpdatedAt: s.UpdatedAt})
		}
		i, ok := index[k.Group.ID]
		if !ok {
			i = len(v.Groups)
			index[k.Group.ID] = i
			v.Groups = append(v.Groups, textGroup{Title: k.Group})
		}
		v.Groups[i].Rows = append(v.Groups[i].Rows, row)
	}
	for i := range v.Groups {
		if v.Groups[i].Title.ID == grpFree.ID {
			sort.SliceStable(v.Groups[i].Rows, func(a, b int) bool { return v.Groups[i].Rows[a].Key < v.Groups[i].Rows[b].Key })
		}
	}
	p := m.page(r, c, c.T("Page texts"), web.Crumb{Label: c.T("Page texts")})
	p.Path, p.Lead = "/pages", c.T("The texts of the public site and of the pages opened in the game, in English and in French. What you save is read at once.")
	webadmin.Guide(p, c.T("A text you have not touched is marked \"default\": it comes with the server and stays correct without you."), web.MoodNeutral)
	p.Data = v
	m.render(w, r, http.StatusOK, "texts", p)
}

type textView struct {
	Tabs        []tab
	CanWrite    bool
	Key         TextKey
	Lang        string
	Langs       []string
	Title, Body string
	Stored      bool
	UpdatedAt   int64
	DefTitle    string
	DefBody     string
	HasDefault  bool
	Errors      []fieldErr
	Preview     bool // preview of the rendering (Markdown)
	NoDB        bool
}

// ErrFor returns the error of the field field ("": none).
func (v textView) ErrFor(field string) string { return errFor(v.Errors, field) }

// textHref returns the page of a text (catalog key or checked free page, language en or
// fr): always a path of this site.
func textHref(key, lang string) string {
	if !validLang(lang) {
		lang = "en"
	}
	return "/pages/" + url.PathEscape(key) + "?lang=" + lang
}

func langOf(r *http.Request) string {
	if l := r.URL.Query().Get("lang"); validLang(l) {
		return l
	}
	if l := r.PostFormValue("lang"); validLang(l) {
		return l
	}
	return "en"
}

func (m *module) textForm(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	key := r.PathValue("key")
	if key == "new" {
		slug := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("slug")))
		if !slugRe.MatchString(slug) {
			m.message(w, r, c, http.StatusUnprocessableEntity, messageView{Tabs: m.tabs(c, "/pages"), Icon: "circle-alert", Title: c.T("Invalid page address"),
				Text: c.T("The address of a free page: 1 to 40 lowercase letters, digits or hyphens (for example \"guide-installation\")."), Href: "/pages", Link: c.T("Back to the texts")})
			return
		}
		// Site path only: slug is checked (lowercase letters, digits, hyphens).
		http.Redirect(w, r, textHref("page."+slug, "en"), http.StatusSeeOther)
		return
	}
	k, ok := LookupText(key)
	if !ok {
		m.message(w, r, c, http.StatusNotFound, messageView{Tabs: m.tabs(c, "/pages"), Icon: "circle-x", Title: c.T("Text not found"),
			Text: c.T("This text key does not exist."), Href: "/pages", Link: c.T("Back to the texts")})
		return
	}
	lang := langOf(r)
	t, _, err := m.texts.Get(r.Context(), key, lang)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v := m.textView(c, k, lang)
	v.Title, v.Body, v.Stored, v.UpdatedAt = t.Title, t.Body, t.Stored, t.UpdatedAt
	m.renderText(w, r, c, http.StatusOK, v)
}

func (m *module) textView(c *webadmin.Ctx, k TextKey, lang string) textView {
	v := textView{Tabs: m.tabs(c, "/pages"), CanWrite: canWrite(c) && m.cfg.DB != nil, Key: k, Lang: lang, Langs: Langs, NoDB: m.cfg.DB == nil}
	v.DefTitle, v.DefBody, v.HasDefault = DefaultText(k.Key, lang)
	return v
}

func (m *module) renderText(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v textView) {
	label := c.Text(v.Key.Label)
	p := m.page(r, c, label, web.Crumb{Label: c.T("Page texts"), Href: "/pages"}, web.Crumb{Label: label})
	p.Path, p.Lead = "/pages", c.Text(v.Key.Help)
	p.Data = v
	m.render(w, r, status, "text", p)
}

func (m *module) saveText(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	key := r.PathValue("key")
	k, ok := LookupText(key)
	if !ok || m.cfg.DB == nil {
		m.message(w, r, c, http.StatusNotFound, messageView{Tabs: m.tabs(c, "/pages"), Icon: "circle-x", Title: c.T("Text not found"),
			Text: c.T("This text key does not exist."), Href: "/pages", Link: c.T("Back to the texts")})
		return
	}
	lang := langOf(r)
	back := textHref(k.Key, lang)
	if r.PostFormValue("op") == "default" {
		if err := m.texts.Reset(r.Context(), actorOf(c), key, lang); err != nil {
			m.fail(w, r, c, err)
			return
		}
		http.Redirect(w, r, back+"&done=default", http.StatusSeeOther)
		return
	}
	v := m.textView(c, k, lang)
	v.Title = strings.TrimSpace(r.PostFormValue("title"))
	v.Body = strings.ReplaceAll(r.PostFormValue("body"), "\r\n", "\n")
	if k.Kind != KindMarkdown {
		v.Body = strings.TrimSpace(v.Body)
	}
	if cur, _, err := m.texts.Get(r.Context(), key, lang); err == nil {
		v.Stored, v.UpdatedAt = cur.Stored, cur.UpdatedAt
	}
	if field, msg := checkText(k, v.Title, v.Body); !msg.IsZero() {
		v.Errors = append(v.Errors, fieldErr{field, c.Text(msg)})
		m.renderText(w, r, c, http.StatusUnprocessableEntity, v)
		return
	}
	if r.PostFormValue("op") != "save" {
		v.Preview = k.Kind == KindMarkdown
		m.renderText(w, r, c, http.StatusOK, v)
		return
	}
	if err := m.texts.Set(r.Context(), actorOf(c), key, lang, v.Title, v.Body); err != nil {
		m.fail(w, r, c, err)
		return
	}
	http.Redirect(w, r, back+"&done=text", http.StatusSeeOther)
}
