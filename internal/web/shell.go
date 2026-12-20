package web

// Skins specific to each space (Page.Shell), read by the layouts
// templates/layouts/admin.html and public.html.

// NavItem is a menu entry.
type NavItem struct {
	Label   string
	Href    string
	Icon    string
	Soon    bool // module of an upcoming batch: "coming soon" page
	Current bool
	// Aria is the aria-current value of a Current item: "" for "page" (the page itself), "true"
	// for a page inside the section (public site).
	Aria string
	Wide bool // public site: entry of the large-screen header, absent from the phone tab bar
}

// NavGroup is a group of the admin menu (empty Title: untitled).
type NavGroup struct {
	Title string
	Items []NavItem
}

// AdminShell holds the menu and the signed-in account of the admin.
type AdminShell struct {
	Nav       []NavGroup
	Login     string
	Name      string
	Role      string // owner, editor, viewer
	RoleLabel string
	Perms     map[string]bool
}

// Can reports whether the signed-in account has this permission.
func (s *AdminShell) Can(perm string) bool { return s != nil && s.Perms[perm] }

// LangLink is a link to the same page in another language.
type LangLink struct {
	Lang    string
	Label   string // short label (EN, FR)
	Name    string // language name (English, Français)
	Href    string
	Current bool
}

// PublicShell holds the navigation and the languages of the public site.
type PublicShell struct {
	Nav       []NavItem
	Langs     []LangLink
	LangQuery string // "?lang=fr" to append to internal links when the language is not the default one, otherwise ""
	Indexing  bool

	// Batch W12 (docs/web/public-site.md): the header and the footer. An empty value keeps
	// the text of the i18n catalog, or removes the element.
	Name       string     // server name (editable text site.name)
	Kicker     string     // logo subtitle
	StatusHref string     // "online" badge of the header, linking to the Status page
	Footer     []NavGroup // link columns of the footer
	About      string     // one sentence under the name, in the footer
	Disclaimer string     // "not affiliated" disclaimer (editable text footer.disclaimer)
	SourceURL  string     // source code of the server (AGPL § 13)
	DiscordURL string
	// Canonical is the canonical address of the page (<link rel="canonical">), absolute;
	// "": none (public address of the site unknown, error page).
	Canonical string
}
